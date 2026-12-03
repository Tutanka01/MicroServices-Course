"""The running app with every other service faked, and the workers played by the test.

Requests go through the real HTTP API and the real database. RabbitMQ is a FakeBroker: the
test reads the published tasks, answers them as a worker would and hands the answer to the
real result consumer. The dispatcher runs one pass at a time, when the test calls dispatch().
"""

import itertools
import uuid

from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.background.dispatcher import dispatch_once
from app.clients.files import DownloadLink, StoredFile
from app.messaging.consumer import ResultConsumer
from app.services import analysis_service
from app.services.task_service import PACKAGE_KIND, TASK_TYPES, TaskResults
from tests.utils.fakes import SUMMARY, FakeAuth, FakeBroker, FakeGuidelines
from tests.utils.messages import FakeIncoming
from tests.utils.tokens import make_token

LINK_EXPIRES = "2026-12-03T10:15:00Z"
BRIEF = ("brief.txt", b"Launch of product X for small businesses.", "text/plain")
_ENVELOPE = ("jobId", "taskId", "campaignId", "companyId", "taskType", "run", "correlationId")


class FakeFiles:
    """Stands in for the File Service: stores briefs, signs links, deletes task files."""

    def __init__(self) -> None:
        self.briefs: list[dict] = []
        self.links: list[dict] = []
        self.deleted: list[tuple[str, int]] = []

    async def store_brief(self, **kwargs) -> StoredFile:
        self.briefs.append(kwargs)
        return StoredFile(f"fil_brief{len(self.briefs)}", kwargs["content_type"],
                          len(kwargs["data"]), "sha")  # fmt: skip

    async def create_download_link(self, **kwargs) -> DownloadLink:
        self.links.append(kwargs)
        return DownloadLink(f"/api/v1/files/{kwargs['file_id']}/download?token=t", LINK_EXPIRES)

    async def delete_task_files(self, *, company_id: str, task_id: str, run: int) -> int:
        self.deleted.append((task_id, run))
        return 1

    async def aclose(self) -> None:
        pass


class Platform:
    def __init__(self, app: FastAPI, client: TestClient, private_key: str) -> None:
        self.app, self.client, self._key = app, client, private_key
        self.broker, self.files = FakeBroker(), FakeFiles()
        app.state.broker = self.broker
        app.state.files_client = self.files
        app.state.auth_client = FakeAuth()
        app.state.guidelines_client = FakeGuidelines()
        # The same handlers as app.main._start_broker
        handlers = {analysis_service.TASK_TYPE: analysis_service.apply_result}
        handlers |= dict.fromkeys(TASK_TYPES, TaskResults(self.files).apply)
        self._consumer = ResultConsumer(app.state.sessionmaker, handlers)
        self._read = 0  # published messages already returned
        self._file_ids = itertools.count(1)

    # --- HTTP API ---

    def call(self, method: str, path: str, token: dict | None = None, **kwargs):
        """Call /api/v1{path} with a token of the default user, changed by `token`."""
        headers = {"Authorization": f"Bearer {make_token(self._key, **(token or {}))}"}
        if method == "POST" and path.endswith("/generate"):
            headers["Idempotency-Key"] = str(uuid.uuid4())
        return self.client.request(method, f"/api/v1{path}", headers=headers, **kwargs)

    def analysed_campaign(self, channels: list[str], token: dict | None = None) -> str:
        """Create a campaign, upload its brief and play the Analysis Worker."""
        body = {"name": "Spring launch", "channels": channels}
        campaign_id = self.call("POST", "/campaigns", token, json=body).json()["campaignId"]
        response = self.call("POST", f"/campaigns/{campaign_id}/brief", token,
                             files={"file": BRIEF})  # fmt: skip
        assert response.status_code == 202, response.text
        [(queue, request)] = self.published()
        assert queue == "campaign.analysis"
        self.answer(request, output={"summary": SUMMARY})
        return campaign_id

    def finished_job(self, campaign_id: str, token: dict | None = None) -> str:
        """Generate, play every worker with a success, and return the SUCCEEDED job id."""
        response = self.call("POST", f"/campaigns/{campaign_id}/generate", token,
                             json={"includeMedia": True})  # fmt: skip
        assert response.status_code == 202, response.text
        for _, request in self.dispatch():
            self.answer(request, assets=[self.asset(request)])
        [(_, package)] = self.dispatch()
        self.answer(package, assets=[self.asset(package)])
        return response.json()["jobId"]

    # --- RabbitMQ and the workers ---

    def published(self) -> list[tuple[str, dict]]:
        """(queue, body) of the messages published since the last call."""
        new = self.broker.published[self._read :]
        self._read += len(new)
        return new

    def dispatch(self) -> list[tuple[str, dict]]:
        """One dispatcher pass; returns what it published."""
        settings = self.app.state.settings
        self.client.portal.call(dispatch_once, self.app.state.sessionmaker, self.broker, settings)
        return self.published()

    def asset(self, request: dict) -> dict:
        """A file the worker stored for this task."""
        if request["taskType"] == "PACKAGING":
            kind, content_type = PACKAGE_KIND, "application/zip"
        elif request["taskType"] == "MEDIA_GENERATION":
            kind, content_type = "IMAGE", "image/png"
        else:
            kind, content_type = request["input"]["assetKind"], "text/markdown"
        file_id = f"fil_{next(self._file_ids)}"
        return {"fileId": file_id, "kind": kind, "contentType": content_type, "sizeBytes": 512}

    def answer(self, request: dict, outcome: str = "succeeded", **fields) -> dict:
        """Send the worker's result for `request` to the consumer; return the result."""
        result = {
            "messageId": f"msg_{uuid.uuid4().hex}",
            "messageType": f"campaign.task.{outcome}",
            "schemaVersion": "1.0",
            **{name: request[name] for name in _ENVELOPE},
            "attempt": 1,
            "occurredAt": "2026-12-03T10:30:15.420Z",
            "error": None,
            **fields,
        }
        self.deliver(result)
        return result

    def deliver(self, result: dict) -> None:
        message = FakeIncoming(result, result["messageId"])
        self.client.portal.call(self._consumer.on_message, message)
        assert message.settled == "ack", message.settled
