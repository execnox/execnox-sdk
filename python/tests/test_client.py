from __future__ import annotations

import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import sys
import tempfile
import threading
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from execnox import ExecnoxAPIError, ExecnoxClient


class _MockState:
    def __init__(self) -> None:
        self.sandboxes: dict[str, dict] = {}
        self.idem_sb: dict[str, str] = {}
        self.idem_cmd: dict[str, str] = {}
        self.commands: dict[str, dict] = {}
        self.outputs: dict[str, list[dict]] = {}
        self.files: dict[str, bytes] = {}
        self.drop_first_create = True
        self.drop_first_cmd = True


def _make_handler(state: _MockState, token: str):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format, *args):
            return

        def _send(self, code: int, payload=None, raw: bytes | None = None):
            self.send_response(code)
            if raw is not None:
                self.send_header("Content-Type", "application/octet-stream")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
                return
            if payload is None:
                self.end_headers()
                return
            b = json.dumps(payload).encode("utf-8")
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(b)))
            self.end_headers()
            self.wfile.write(b)

        def _auth_ok(self) -> bool:
            if self.headers.get("Authorization") != f"Bearer {token}":
                self._send(401, {"error": "unauthorized"})
                return False
            return True

        def do_POST(self):
            if not self._auth_ok():
                return
            length = int(self.headers.get("Content-Length", "0"))
            body = json.loads(self.rfile.read(length) or b"{}")
            idem = self.headers.get("Idempotency-Key", "")

            if self.path == "/v1/sandboxes":
                if idem in state.idem_sb:
                    sb = dict(state.sandboxes[state.idem_sb[idem]], replayed=True)
                    self._send(202, sb)
                    return
                sb_id = "11111111111111111111111111111111"
                sb = {
                    "id": sb_id,
                    "status": "ready",
                    "profile": body.get("profile", "pilot"),
                    "vcpu": 2,
                    "mem_mib": 4096,
                    "created_at": "2026-12-24T15:00:00Z",
                    "execution_deadline_at": "2026-12-26T15:00:00Z",
                    "hard_deadline_at": "2026-12-26T17:00:00Z",
                    "status_url": f"/v1/sandboxes/{sb_id}",
                }
                state.sandboxes[sb_id] = sb
                state.idem_sb[idem] = sb_id
                if state.drop_first_create:
                    state.drop_first_create = False
                    self._send(502, {"error": "simulated dropped create ack"})
                    return
                self._send(202, sb)
                return

            if self.path.endswith("/commands"):
                sb_id = self.path.split("/")[3]
                if idem in state.idem_cmd:
                    cmd = dict(state.commands[state.idem_cmd[idem]], replayed=True)
                    self._send(202, cmd)
                    return
                argv = body.get("argv", [])
                cmd_id = f"cmd_{len(state.commands) + 1:08x}"
                exit_code = 7 if any("exit 7" in a for a in argv) else 0
                cmd = {
                    "id": cmd_id,
                    "sandbox_id": sb_id,
                    "status": "exited",
                    "exit_code": exit_code,
                    "timeout_seconds": body.get("timeout_seconds", 300),
                    "stdout_bytes": 12 if exit_code == 0 else 0,
                    "stderr_bytes": 0 if exit_code == 0 else 5,
                    "truncated": False,
                    "created_at": "2026-12-24T15:00:01Z",
                    "status_url": f"/v1/sandboxes/{sb_id}/commands/{cmd_id}",
                    "output_url": f"/v1/sandboxes/{sb_id}/commands/{cmd_id}/output",
                }
                state.commands[cmd_id] = cmd
                state.idem_cmd[idem] = cmd_id
                if exit_code == 0:
                    state.outputs[cmd_id] = [
                        {"stream": "stdout", "offset": 0, "data": "part1\n"},
                        {"stream": "stdout", "offset": 6, "data": "part2\n"},
                    ]
                else:
                    state.outputs[cmd_id] = [{"stream": "stderr", "offset": 0, "data": "boom\n"}]
                if state.drop_first_cmd:
                    state.drop_first_cmd = False
                    self._send(502, {"error": "simulated dropped start ack"})
                    return
                self._send(202, cmd)
                return

            self._send(404, {"error": "not found"})

        def do_PUT(self):
            if not self._auth_ok():
                return
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length)
            rel = self.path.split("/files/", 1)[1]
            state.files[rel] = raw
            self._send(200, {"path": rel, "size": len(raw), "sha256": hashlib.sha256(raw).hexdigest()})

        def do_GET(self):
            if not self._auth_ok():
                return
            if "/files/" in self.path:
                rel = self.path.split("/files/", 1)[1]
                if rel not in state.files:
                    self._send(404, {"error": "file not found"})
                    return
                self._send(200, raw=state.files[rel])
                return
            if "/output" in self.path:
                base, _, query = self.path.partition("?")
                cmd_id = base.split("/")[5]
                cursor = 0
                for kv in query.split("&"):
                    if kv.startswith("cursor="):
                        cursor = int(kv.split("=")[1])
                chunks = [ch for ch in state.outputs.get(cmd_id, []) if ch["offset"] >= cursor]
                # Return 1 chunk per call to test cursor resumption
                if len(chunks) > 1:
                    first = chunks[0]
                    next_c = first["offset"] + len(first["data"])
                    self._send(200, {"command_id": cmd_id, "status": "running", "cursor": cursor, "next_cursor": next_c, "chunks": [first], "eof": False, "truncated": False})
                    return
                next_c = cursor
                if chunks:
                    next_c = chunks[-1]["offset"] + len(chunks[-1]["data"])
                self._send(200, {"command_id": cmd_id, "status": "exited", "cursor": cursor, "next_cursor": next_c, "chunks": chunks, "eof": True, "truncated": False})
                return
            if "/commands/" in self.path:
                cmd_id = self.path.split("/")[5]
                self._send(200, state.commands[cmd_id])
                return
            sb_id = self.path.split("/")[3]
            if sb_id not in state.sandboxes:
                self._send(404, {"error": "sandbox not found"})
                return
            self._send(200, state.sandboxes[sb_id])

        def do_DELETE(self):
            if not self._auth_ok():
                return
            base = self.path.split("?")[0]
            sb_id = base.split("/")[3]
            state.sandboxes.pop(sb_id, None)
            if "sync=true" in self.path:
                self._send(204)
            else:
                self._send(202, {"id": sb_id, "status": "deleting", "profile": "pilot", "vcpu": 2, "mem_mib": 4096, "created_at": "", "execution_deadline_at": "", "hard_deadline_at": "", "status_url": f"/v1/sandboxes/{sb_id}"})

    return Handler


class ExecnoxPythonSDKTests(unittest.TestCase):
    def setUp(self) -> None:
        self.token = "a" * 64
        self.state = _MockState()
        self.server = HTTPServer(("127.0.0.1", 0), _make_handler(self.state, self.token))
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        host, port = self.server.server_address
        self.client = ExecnoxClient(f"http://{host}:{port}", self.token, max_retries=3, retry_backoff=0.01)

    def tearDown(self) -> None:
        self.server.shutdown()
        self.server.server_close()

    def test_full_workflow_retry_resume_exit_codes_and_404(self) -> None:
        # 1. Create transparently retries dropped 502 with same Idempotency-Key -> replayed=True
        sb = self.client.create_sandbox(profile="pilot", wait=True)
        self.assertEqual(sb.status, "ready")
        self.assertTrue(len(self.state.sandboxes) == 1)

        # 2. Upload + download file with SHA-256 check
        payload = b"python-sdk-payload\n"
        up = self.client.upload_file(sb.id, "src/in.txt", payload)
        self.assertEqual(up.sha256, hashlib.sha256(payload).hexdigest())
        with tempfile.TemporaryDirectory() as tmpdir:
            dst = Path(tmpdir) / "out.txt"
            got = self.client.download_file(sb.id, "src/in.txt", dest_path=dst)
            self.assertEqual(got, payload)
            self.assertEqual(dst.read_bytes(), payload)

        # 3. Start command (retries dropped 502 with same key), partial read, then resume via stream_output
        cmd = self.client.start_command(sb.id, ["/bin/sh", "-c", "echo part1; echo part2"])
        self.assertTrue(cmd.replayed)
        first = self.client.read_output(sb.id, cmd.id, cursor=0)
        self.assertEqual(first.chunks[0].data, "part1\n")
        self.assertFalse(first.eof)

        done, final_cur, out_tail, err_tail = self.client.stream_output(sb.id, cmd.id, cursor=first.next_cursor)
        self.assertEqual(done.exit_code, 0)
        self.assertEqual(out_tail, "part2\n")
        self.assertEqual(err_tail, "")
        self.assertEqual(final_cur, 12)

        # 4. Nonzero exit code (exit 7) + stderr
        cmd7 = self.client.start_command(sb.id, ["/bin/sh", "-c", "echo boom >&2; exit 7"])
        done7, _, _, err7 = self.client.stream_output(sb.id, cmd7.id)
        self.assertEqual(done7.exit_code, 7)
        self.assertEqual(err7, "boom\n")

        # 5. Missing/expired sandbox ID -> ExecnoxAPIError(404)
        with self.assertRaises(ExecnoxAPIError) as ctx:
            self.client.get_sandbox("00000000000000000000000000000000")
        self.assertTrue(ctx.exception.is_not_found)

        # 6. Delete synchronously
        self.client.delete_sandbox(sb.id, sync=True)
        with self.assertRaises(ExecnoxAPIError) as ctx2:
            self.client.get_sandbox(sb.id)
        self.assertTrue(ctx2.exception.is_not_found)


if __name__ == "__main__":
    unittest.main()
