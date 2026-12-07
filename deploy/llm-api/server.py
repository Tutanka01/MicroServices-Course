"""Stand-in for the LLM that the analysis worker calls (POST /api/v1/analyze).

Dev and demo only. No model and no network access: the analysis is built from the brief text,
so the same brief always gives the same result. The answer follows the analysis contract
(output.summary of BRIEF_ANALYSIS, input.analysis of the text tasks): summary and keyMessages
are always present and non-empty.
"""

import json
import re
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MAX_BODY_BYTES = 25 * 1024 * 1024  # briefs are at most 20 MB
MAX_SUMMARY_CHARS = 400
MAX_KEY_MESSAGES = 3
MAX_MESSAGE_CHARS = 160
FALLBACK_SUMMARY = "Campaign brief received; no readable text could be extracted."


def readable_text(content: str) -> str:
    """Keep printable text only (binary briefs such as PDF arrive decoded as UTF-8 with errors)."""
    words = re.findall(r"[A-Za-z0-9À-ÿ'’,.;:!?%€$()-]+", content)
    return " ".join(word for word in words if len(word) < 40)


def sentences(text: str) -> list[str]:
    parts = re.split(r"(?<=[.!?])\s+", text)
    return [part.strip() for part in parts if len(part.strip()) >= 20]


def analyse(brief: dict) -> dict:
    text = readable_text(str(brief.get("content", "")))
    found = sentences(text)
    summary = " ".join(found)[:MAX_SUMMARY_CHARS].strip() if found else text[:MAX_SUMMARY_CHARS].strip()
    summary = summary or FALLBACK_SUMMARY
    key_messages = [s[:MAX_MESSAGE_CHARS] for s in found[:MAX_KEY_MESSAGES]] or [summary[:MAX_MESSAGE_CHARS]]
    return {
        "summary": summary,
        "keyMessages": key_messages,
        "targetAudience": "Professionals interested in the product",
        "tone": "Professional and friendly",
        "sourceLanguage": "en",
    }


class Handler(BaseHTTPRequestHandler):
    def _send(self, status: int, body: dict) -> None:
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self) -> None:  # noqa: N802 (http.server naming)
        if self.path == "/health":
            self._send(200, {"status": "UP"})
        else:
            self._send(404, {"error": "not found"})

    def do_POST(self) -> None:  # noqa: N802
        if self.path != "/api/v1/analyze":
            self._send(404, {"error": "not found"})
            return
        length = int(self.headers.get("Content-Length") or 0)
        if length <= 0 or length > MAX_BODY_BYTES:
            self._send(400, {"error": "missing or too large body"})
            return
        try:
            request = json.loads(self.rfile.read(length))
        except ValueError:
            self._send(400, {"error": "body is not JSON"})
            return
        brief = request.get("brief") if isinstance(request, dict) else None
        self._send(200, analyse(brief if isinstance(brief, dict) else {}))

    def log_message(self, format: str, *args) -> None:  # one short line per request, probes excluded
        if self.path != "/health":
            print(f"llm-api {self.command} {self.path} -> {args[1] if len(args) > 1 else ''}", flush=True)


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
