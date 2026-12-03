import hashlib
import unittest

class FileUploadContractTests(unittest.TestCase):
    def test_sha256_is_hex_digest(self):
        data = b"brightfield"
        digest = hashlib.sha256(data).hexdigest()
        self.assertEqual(len(digest), 64)
        self.assertEqual(digest, hashlib.sha256(data).hexdigest())

if __name__ == "__main__":
    unittest.main()
