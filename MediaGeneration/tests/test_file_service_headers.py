import hashlib
import unittest
from unittest.mock import Mock

from src.services.file_service import FileServiceClient


class FileServiceTests(unittest.TestCase):

    def test_sha256_is_hex_digest(self):
        content = b"hello"

        self.assertEqual(
            hashlib.sha256(content).hexdigest(),
            "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
        )

    def test_upload_raw_body_and_headers(self):
        session = Mock()
        response = Mock(status_code=201)
        response.json.return_value = {
            "fileId": "f1",
            "contentType": "image/png",
            "sizeBytes": 3,
        }
        session.post.return_value = response

        client = FileServiceClient(session)

        out = client.upload(
            content=b"abc",
            content_type="image/png",
            task_id="t1",
            campaign_id="c1",
            company_id="co1",
            run="1",
        )

        args, kwargs = session.post.call_args

        self.assertEqual(kwargs["data"], b"abc")
        self.assertEqual(kwargs["headers"]["Content-Type"], "image/png")
        self.assertEqual(kwargs["headers"]["Content-Length"], "3")
        self.assertEqual(
            kwargs["headers"]["X-Content-SHA256"],
            hashlib.sha256(b"abc").hexdigest(),
        )
        self.assertNotIn("files", kwargs)

        self.assertEqual(
            kwargs["params"],
            {
                "companyId": "co1",
                "kind": "asset",
                "campaignId": "c1",
                "taskId": "t1",
                "run": "1",
            },
        )

        self.assertEqual(out["fileId"], "f1")


if __name__ == "__main__":
    unittest.main()
