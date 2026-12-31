"""Process behaviour in the container: heartbeat, healthcheck, SIGTERM, logs, configuration."""
import dataclasses
import json
import logging
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

from src.config import settings
from src.messaging import consumer

ROOT = Path(__file__).resolve().parents[1]


class RuntimeTests(unittest.TestCase):

    def test_healthcheck_command(self):
        dockerfile = (ROOT / "Dockerfile").read_text(encoding="utf-8")
        code = re.search(r'CMD python -c "(.*)"', dockerfile).group(1)

        with tempfile.TemporaryDirectory() as folder:
            heartbeat = Path(folder) / "heartbeat"

            def healthy():
                env = os.environ | {"HEARTBEAT_FILE": str(heartbeat)}
                return subprocess.run([sys.executable, "-c", code], env=env, capture_output=True).returncode == 0

            self.assertFalse(healthy())  # missing
            heartbeat.touch()
            self.assertTrue(healthy())
            old = time.time() - 61
            os.utime(heartbeat, (old, old))
            self.assertFalse(healthy())

    def test_run_beats_and_stops_on_sigterm(self):
        with tempfile.TemporaryDirectory() as folder:
            heartbeat = Path(folder) / "heartbeat"
            config = dataclasses.replace(settings, heartbeat_file=str(heartbeat))
            with patch.object(consumer, "settings", config), \
                    patch.object(consumer.pika, "BlockingConnection") as connect, \
                    patch.object(consumer.signal, "signal") as on_signal, \
                    patch.object(consumer.logging, "basicConfig"):
                consumer.run()
                connection = connect.return_value
                channel = connection.channel.return_value

                self.assertTrue(heartbeat.exists())
                delay, beat_again = connection.call_later.call_args.args
                self.assertEqual(delay, 5)
                heartbeat.unlink()
                beat_again()
                self.assertTrue(heartbeat.exists())

                signum, handler = on_signal.call_args.args
                self.assertEqual(signum, signal.SIGTERM)
                handler(signum, None)
                connection.add_callback_threadsafe.assert_called_once_with(channel.stop_consuming)
                connection.close.assert_called_once()

    def test_logs_are_json_lines_with_ids(self):
        record = logging.makeLogRecord({"msg": "done %s", "args": ("ok",), "levelname": "INFO", "taskId": "t1"})
        line = json.loads(consumer.JsonFormatter().format(record))
        self.assertEqual((line["event"], line["level"], line["taskId"]), ("done ok", "INFO", "t1"))
        self.assertNotIn("jobId", line)

    def test_env_example_lists_exactly_the_settings(self):
        config = (ROOT / "src" / "config.py").read_text(encoding="utf-8")
        example = (ROOT / ".env.example").read_text(encoding="utf-8")
        read = set(re.findall(r'(?:getenv|_int|_float)\("([A-Z0-9_]+)"', config))
        listed = set(re.findall(r"^([A-Z0-9_]+)=", example, re.MULTILINE))
        self.assertEqual(listed, read)


if __name__ == "__main__":
    unittest.main()
