import unittest
from src.models.messages import validate_media_task, MessageValidationError, build_started_event, build_success_result

def sample(): return {
        "messageId": "msg-1",
        "messageType": "campaign.media.requested",
        "schemaVersion": "1.0",
        "taskType": "MEDIA_GENERATION",
        "jobId": "job-1",
        "taskId": "task-1",
        "campaignId": "campaign-1",
        "companyId": "company-1",
        "attempt": 1,
        "correlationId": "corr-1",
        "run": "run-1",
        "channel": "LINKEDIN",
        "assetKind": "IMAGE",
        "input": {"prompt": "Test image", "format": "png"},
    }
class MessageTests(unittest.TestCase):
 def test_valid_message(self): self.assertEqual(validate_media_task(sample()).channel,"LINKEDIN")
 def test_video_rejected(self):
  p=sample(); p["assetKind"]="VIDEO"
  with self.assertRaises(MessageValidationError): validate_media_task(p)
 def test_missing_run_rejected(self):
  p=sample(); del p["run"]
  with self.assertRaises(MessageValidationError): validate_media_task(p)
 def test_all_four_channels_allowed(self):
  for c in ("LINKEDIN","INSTAGRAM","TIKTOK","WEB"):
   p=sample(); p["channel"]=c; self.assertEqual(validate_media_task(p).channel,c)
 def test_started_event_type(self): self.assertEqual(build_started_event(validate_media_task(sample()))["messageType"],"campaign.task.started")
 def test_success_copies_file_metadata(self):
  r=build_success_result(validate_media_task(sample()),{"fileId":"f1","contentType":"image/png","sizeBytes":10})
  self.assertEqual(r["output"],{"fileId":"f1","contentType":"image/png","sizeBytes":10,"assetKind":"IMAGE","channel":"LINKEDIN"})
if __name__=="__main__": unittest.main()
