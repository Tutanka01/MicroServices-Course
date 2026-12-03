import unittest
from src.services.media_provider import SimulatedMediaProvider
class ProviderTests(unittest.TestCase):
 def test_generates_png(self):
  asset=SimulatedMediaProvider().generate({"channel":"WEB","input":{"prompt":"test"}},timeout_seconds=5)
  self.assertEqual(asset.content_type,"image/png"); self.assertTrue(asset.content.startswith(b"\x89PNG\r\n\x1a\n"))
if __name__=="__main__": unittest.main()
