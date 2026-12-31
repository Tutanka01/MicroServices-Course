"""Shared helpers of the validation experiments: HTTP client, docker, fault injection, statistics.

Standard library only. Everything goes through the gateway, like a browser would.
"""

import http.client
import io
import json
import os
import re
import secrets
import ssl
import statistics
import subprocess
import threading
import time
import uuid
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
RESULTS = Path(os.environ.get("RESULTS_DIR", Path(__file__).parent / "results"))
ENV = dict(re.findall(r"^([A-Z_0-9]+)=(.*)$", (ROOT / ".env").read_text(), re.M))
PORT = int(ENV.get("BRIGHTFIELD_HTTPS_PORT", "443"))
HTTP_PORT = int(ENV.get("BRIGHTFIELD_HTTP_PORT", "8080"))
TLS = ssl.create_default_context(cafile=str(ROOT / "api-gateway/certs/tls.crt"))
FINAL = {"SUCCEEDED", "PARTIALLY_SUCCEEDED", "FAILED"}
CHANNELS = ["LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"]


def http_call(method, path, token=None, body=None, headers=None, timeout=60):
    """Return (status, headers, body bytes, seconds). Status 0 means no answer."""
    headers = dict(headers or {})
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if isinstance(body, dict):
        body, headers["Content-Type"] = json.dumps(body).encode(), "application/json"
    start = time.perf_counter()
    connection = http.client.HTTPSConnection("127.0.0.1", PORT, context=TLS, timeout=timeout)
    try:
        try:
            connection.request(method, path, body, headers)
        except BrokenPipeError:
            pass  # refused before the end of the upload (413): the answer is already there
        answer = connection.getresponse()
        data = answer.read()
        return answer.status, dict(answer.getheaders()), data, time.perf_counter() - start
    except (OSError, http.client.HTTPException) as error:
        return 0, {}, str(error).encode(), time.perf_counter() - start
    finally:
        connection.close()


def expect(status, *args, **kwargs):
    got, _, data, _ = http_call(*args, **kwargs)
    if got != status:
        raise RuntimeError(f"{args[0]} {args[1]}: expected {status}, got {got}: {data[:300]!r}")
    return json.loads(data) if data[:1] in (b"{", b"[") else data


def multipart(filename, content):
    boundary = uuid.uuid4().hex
    head = (
        f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\n'
        "Content-Type: application/octet-stream\r\n\r\n"
    )
    body = head.encode() + content + f"\r\n--{boundary}--\r\n".encode()
    return body, {"Content-Type": f"multipart/form-data; boundary={boundary}"}


def pptx_brief(megabytes):
    """A presentation with a few lines of text and one incompressible picture of the given size."""
    lines = [
        "We are launching Ember Roast, a single-origin coffee from small farms in Colombia.",
        "The goal is to reach young urban professionals who care about where their coffee comes from.",
        "Key message: every bag is traceable to the farm and paid at a fair price.",
    ]
    text = "".join(f"<x:p><x:r><x:t>{line}</x:t></x:r></x:p>" for line in lines)
    uri = "http://schemas.openxmlformats.org/drawingml/2006/main"
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as z:
        z.writestr("[Content_Types].xml", "<Types/>")
        z.writestr("ppt/slides/slide1.xml", f'<x:sld xmlns:x="{uri}">{text}</x:sld>')
        z.writestr("ppt/media/image1.bin", os.urandom(int(megabytes * 1024 * 1024)))
    return out.getvalue()


LOGO = bytes.fromhex(
    "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c489"
    "0000000d49444154789c6360f8cfc0f01f0005050101a5f645400000000049454e44ae426082"
)


class Company:
    """A new client company with one marketing user and a complete brand profile."""

    def __init__(self, name):
        self.name = name
        self.email = f"exp-{uuid.uuid4().hex[:12]}@example.test"
        self.password = "Exp-" + secrets.token_hex(12)
        account = {"email": self.email, "password": self.password, "companyName": name, "fullName": "Load Tester"}
        expect(201, "POST", "/api/v1/auth/register", body=account)
        self.login()
        logo = expect(201, "POST", "/api/v1/files/logos?filename=logo.png", self.token, LOGO, {"Content-Type": "image/png"})
        profile = {"name": name, "logoFileId": logo["fileId"], "colours": ["#1F5BFF"]}
        expect(200, "PUT", "/api/v1/company/profile", self.token, profile)

    def login(self):
        self.token = expect(200, "POST", "/api/v1/auth/login", body={"email": self.email, "password": self.password})["accessToken"]

    def campaign(self, name="Ember Roast launch", channels=CHANNELS):
        return expect(201, "POST", "/api/v1/campaigns", self.token, {"name": name, "channels": channels})["campaignId"]

    def upload(self, campaign, content, filename="brief.pptx"):
        body, headers = multipart(filename, content)
        return http_call("POST", f"/api/v1/campaigns/{campaign}/brief", self.token, body, headers)

    def wait_analysis(self, campaign, timeout=120):
        end = time.time() + timeout
        while time.time() < end:
            code, _, data, _ = http_call("GET", f"/api/v1/campaigns/{campaign}/analysis", self.token)
            if code == 200 and json.loads(data)["status"] in ("ANALYSED", "FAILED"):
                return json.loads(data)["status"]
            time.sleep(0.5)
        return "TIMEOUT"

    def ready_campaign(self, content=None, channels=CHANNELS):
        """A campaign whose brief is analysed: only the generation is left to launch. A brief whose
        analysis got lost is sent again, like a user would, and reported: only campaign-manager v1.0
        (E8) can still lose one, since later versions store the brief before they request it."""
        campaign = self.campaign(channels=channels)
        for _ in range(5):
            status, _, data, _ = self.upload(campaign, content or pptx_brief(0.05))
            if status in (502, 504):  # the gateway chose a replica that was just stopped (E8)
                print(f"brief of {campaign}: {status} from the gateway, sent again", flush=True)
                time.sleep(1)
                continue
            if status != 202:
                raise RuntimeError(f"upload: {status} {data[:200]!r}")
            if self.wait_analysis(campaign, timeout=15) == "ANALYSED":
                return campaign
            print(f"brief of {campaign} not analysed: sent again", flush=True)
        raise RuntimeError("the brief was not analysed")

    def generate(self, campaign, media=True):
        return http_call("POST", f"/api/v1/campaigns/{campaign}/generate", self.token, {"includeMedia": media},
                         {"Idempotency-Key": uuid.uuid4().hex})

    def launch(self, campaign, media=True):
        status, _, data, _ = self.generate(campaign, media)
        if status != 202:
            raise RuntimeError(f"generate: {status} {data[:200]!r}")
        return json.loads(data)["jobId"]

    def job(self, campaign, job):
        return expect(200, "GET", f"/api/v1/campaigns/{campaign}/jobs/{job}", self.token)

    def wait_job(self, campaign, job, timeout=300, every=0.5):
        """Poll like the web app: a failed poll is not the end, the next one asks again."""
        end, state = time.time() + timeout, {"status": "TIMEOUT", "tasks": []}
        while time.time() < end:
            status, _, data, _ = http_call("GET", f"/api/v1/campaigns/{campaign}/jobs/{job}", self.token)
            if status == 200:
                state = json.loads(data)
                if state["status"] in FINAL:
                    break
            time.sleep(every)
        return state

    def package(self, campaign):
        """Download the ZIP; return (manifest, names in the ZIP)."""
        url = expect(200, "GET", f"/api/v1/campaigns/{campaign}/package", self.token)["url"]
        with zipfile.ZipFile(io.BytesIO(expect(200, "GET", url))) as z:
            return json.loads(z.read("manifest.json")), z.namelist()


class Probe(threading.Thread):
    """Calls the public API at a steady rate, to measure what users see during a fault."""

    def __init__(self, company, rate=10):
        super().__init__(daemon=True)
        self.company, self.rate, self.calls, self.running = company, rate, [], True

    def _call(self):
        at = time.time()
        status, _, _, seconds = http_call("GET", "/api/v1/campaigns", self.company.token, timeout=10)
        self.calls.append((at, status, seconds))

    def run(self):
        while self.running:
            threading.Thread(target=self._call, daemon=True).start()
            time.sleep(1 / self.rate)

    def stop(self):
        self.running = False
        time.sleep(1.5)
        ok = [c for c in self.calls if 200 <= c[1] < 400]
        failures = {}
        for _, status, _ in self.calls:
            if not 200 <= status < 400:
                failures[str(status)] = failures.get(str(status), 0) + 1
        return {"requests": len(self.calls), "successRate": round(100 * len(ok) / len(self.calls), 2),
                "failures": failures, "calls": [[round(at, 2), status, round(1000 * s, 1)] for at, status, s in self.calls],
                "p95Ms": round(1000 * percentile([c[2] for c in ok], 95), 1)}


def percentile(values, p):
    values = sorted(values)
    return values[min(len(values) - 1, int(len(values) * p / 100))]


def median(values):
    return round(statistics.median(values), 2)


def sh(*command, check=True):
    done = subprocess.run(command, capture_output=True, text=True, cwd=ROOT)
    if check and done.returncode:
        raise RuntimeError(f"{' '.join(command)}: {done.stderr.strip()[-500:]}")
    return done.stdout.strip()


def compose(*args, check=True):
    return sh("docker", "compose", *args, check=check)


def replicas(service):
    return compose("ps", "-q", service).split()


def inspect(container, template):
    return sh("docker", "inspect", "-f", template, container)


def health(container):
    return inspect(container, "{{.State.Running}} {{.State.Health.Status}}") == "true healthy"


def wait_healthy(service, count, timeout=120):
    end = time.time() + timeout
    while time.time() < end:
        found = replicas(service)
        if len(found) == count and all(health(c) for c in found):
            return
        time.sleep(0.5)
    raise RuntimeError(f"{service}: {count} healthy replicas expected")


def scale(service, count):
    compose("up", "-d", "--no-deps", "--no-recreate", "--scale", f"{service}={count}", service)
    wait_healthy(service, count)


def crash(container):
    """SIGKILL the main process from the host PID namespace: a real crash, unlike `docker kill`,
    which Docker takes for a manual stop and never restarts."""
    pid = inspect(container, "{{.State.Pid}}")
    sh("docker", "run", "--rm", "--privileged", "--pid=host", "alpine:3", "kill", "-9", pid)


def queue_depths():
    out = compose("exec", "-T", "rabbitmq", "rabbitmqctl", "-q", "list_queues", "name", "messages")
    return {name: int(n) for name, n in (line.split() for line in out.splitlines()[1:])}


def set_llm(name):
    """Pick a behaviour of the simulated LLM: normal, slow, fast or outage."""
    control = ROOT / f"campaign-generation-worker/scripts/sim-control/{name}.json"
    sh("docker", "cp", str(control), f"{replicas('generation-worker')[0]}:/data/sim-control.json")
    time.sleep(1.5)  # read again within a second


def worker_logs(since, *services):
    """JSON log lines of the generation workers (or of `services`) since an epoch time."""
    out = compose("logs", "--no-color", "--no-log-prefix", "--since", str(int(since)), *(services or ["generation-worker"]))
    return [json.loads(line) for line in out.splitlines() if line.startswith("{")]


def save(name, data):
    RESULTS.mkdir(parents=True, exist_ok=True)
    (RESULTS / f"{name}.json").write_text(json.dumps(data, indent=2) + "\n")
    print(json.dumps(data, indent=2)[:3000], flush=True)
