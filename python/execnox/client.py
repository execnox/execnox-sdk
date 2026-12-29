"""Retry-safe Python client for the Execnox Compute REST API."""

from __future__ import annotations

from dataclasses import dataclass
import json
import os
from pathlib import Path
import secrets
import time
from typing import Callable, List, Optional, Tuple, Union
import urllib.error
import urllib.parse
import urllib.request


RETRYABLE_STATUSES = frozenset({502, 503, 504})


def new_idempotency_key(prefix: str = "req") -> str:
    return f"{prefix}-{secrets.token_hex(12)}"


class ExecnoxAPIError(RuntimeError):
    """Non-2xx HTTP response returned by an Execnox Compute Node Agent."""

    def __init__(self, status_code: int, message: str = "") -> None:
        self.status_code = status_code
        self.message = message
        detail = f": {message}" if message else ""
        super().__init__(f"execnox API error (HTTP {status_code}){detail}")

    @property
    def is_not_found(self) -> bool:
        return self.status_code == 404

    @property
    def is_conflict(self) -> bool:
        return self.status_code == 409

    @property
    def is_capacity_exhausted(self) -> bool:
        return self.status_code == 429

    @property
    def is_too_large(self) -> bool:
        return self.status_code == 413

    @property
    def is_disk_full(self) -> bool:
        return self.status_code == 507


@dataclass(frozen=True)
class Sandbox:
    id: str
    status: str
    profile: str
    vcpu: int
    mem_mib: int
    created_at: str
    execution_deadline_at: str
    hard_deadline_at: str
    status_url: str
    image: str = ""
    ready_at: str = ""
    deleted_at: str = ""
    failure_reason: str = ""
    replayed: bool = False

    @classmethod
    def from_dict(cls, d: dict) -> "Sandbox":
        return cls(
            id=d["id"],
            status=d["status"],
            profile=d.get("profile", ""),
            vcpu=int(d.get("vcpu", 0)),
            mem_mib=int(d.get("mem_mib", 0)),
            created_at=d.get("created_at", ""),
            execution_deadline_at=d.get("execution_deadline_at", ""),
            hard_deadline_at=d.get("hard_deadline_at", ""),
            status_url=d.get("status_url", ""),
            image=d.get("image", ""),
            ready_at=d.get("ready_at", ""),
            deleted_at=d.get("deleted_at", ""),
            failure_reason=d.get("failure_reason", ""),
            replayed=bool(d.get("replayed", False)),
        )


@dataclass(frozen=True)
class Command:
    id: str
    sandbox_id: str
    status: str
    timeout_seconds: int
    stdout_bytes: int
    stderr_bytes: int
    truncated: bool
    created_at: str
    status_url: str
    output_url: str
    exit_code: Optional[int] = None
    error: str = ""
    started_at: str = ""
    finished_at: str = ""
    replayed: bool = False

    @property
    def is_terminal(self) -> bool:
        return self.status not in ("queued", "running")

    @classmethod
    def from_dict(cls, d: dict) -> "Command":
        return cls(
            id=d["id"],
            sandbox_id=d["sandbox_id"],
            status=d["status"],
            timeout_seconds=int(d.get("timeout_seconds", 0)),
            stdout_bytes=int(d.get("stdout_bytes", 0)),
            stderr_bytes=int(d.get("stderr_bytes", 0)),
            truncated=bool(d.get("truncated", False)),
            created_at=d.get("created_at", ""),
            status_url=d.get("status_url", ""),
            output_url=d.get("output_url", ""),
            exit_code=d.get("exit_code"),
            error=d.get("error", ""),
            started_at=d.get("started_at", ""),
            finished_at=d.get("finished_at", ""),
            replayed=bool(d.get("replayed", False)),
        )


@dataclass(frozen=True)
class OutputChunk:
    stream: str
    offset: int
    data: str


@dataclass(frozen=True)
class OutputPage:
    command_id: str
    status: str
    cursor: int
    next_cursor: int
    chunks: List[OutputChunk]
    eof: bool
    truncated: bool

    @classmethod
    def from_dict(cls, d: dict) -> "OutputPage":
        chunks = [
            OutputChunk(
                stream=ch.get("stream", "stdout"),
                offset=int(ch.get("offset", 0)),
                data=ch.get("data", ""),
            )
            for ch in (d.get("chunks") or [])
        ]
        return cls(
            command_id=d.get("command_id", ""),
            status=d.get("status", ""),
            cursor=int(d.get("cursor", 0)),
            next_cursor=int(d.get("next_cursor", 0)),
            chunks=chunks,
            eof=bool(d.get("eof", False)),
            truncated=bool(d.get("truncated", False)),
        )


@dataclass(frozen=True)
class FileUploadResult:
    path: str
    size: int
    sha256: str

    @classmethod
    def from_dict(cls, d: dict) -> "FileUploadResult":
        return cls(path=d["path"], size=int(d["size"]), sha256=d["sha256"])


def _decode_error(status: int, body: bytes) -> ExecnoxAPIError:
    try:
        parsed = json.loads(body.decode("utf-8", errors="replace"))
        if isinstance(parsed, dict) and parsed.get("error"):
            return ExecnoxAPIError(status, str(parsed["error"]))
    except ValueError:
        pass
    return ExecnoxAPIError(status, body.decode("utf-8", errors="replace").strip())


def _encode_remote_path(rel_path: str) -> str:
    return "/".join(urllib.parse.quote(seg, safe="") for seg in rel_path.split("/"))


class ExecnoxClient:
    """Retry-safe client for the Execnox Compute REST API."""

    def __init__(
        self,
        base_url: str = "http://127.0.0.1:17890",
        token: str = "",
        *,
        timeout: float = 60.0,
        max_retries: int = 3,
        retry_backoff: float = 0.2,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token.strip()
        self.timeout = timeout
        self.max_retries = max_retries
        self.retry_backoff = retry_backoff

    @classmethod
    def from_env(cls) -> "ExecnoxClient":
        base_url = os.environ.get("EXECNOX_API", "http://127.0.0.1:17890")
        token = os.environ.get("EXECNOX_TOKEN", "").strip()
        if not token:
            token_file = os.environ.get("EXECNOX_TOKEN_FILE", "").strip()
            if token_file:
                token = Path(token_file).read_text(encoding="utf-8").strip()
        if not token:
            raise ValueError("Set EXECNOX_TOKEN or EXECNOX_TOKEN_FILE")
        return cls(base_url=base_url, token=token)

    def _request_json(
        self,
        method: str,
        path: str,
        payload: Optional[dict] = None,
        *,
        idempotency_key: Optional[str] = None,
        retryable: bool = True,
    ) -> Optional[dict]:
        data = json.dumps(payload).encode("utf-8") if payload is not None else None
        headers = {"Authorization": f"Bearer {self.token}"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        if idempotency_key:
            headers["Idempotency-Key"] = idempotency_key

        attempts = (1 + self.max_retries) if retryable else 1
        last_err: Optional[Exception] = None

        for attempt in range(attempts):
            if attempt > 0:
                time.sleep(self.retry_backoff * (2 ** (attempt - 1)))
            req = urllib.request.Request(
                f"{self.base_url}{path}",
                data=data,
                headers=headers,
                method=method,
            )
            try:
                with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                    raw = resp.read()
                    if not raw.strip():
                        return None
                    return json.loads(raw.decode("utf-8"))
            except urllib.error.HTTPError as exc:
                raw = exc.read()
                api_err = _decode_error(exc.code, raw)
                if retryable and exc.code in RETRYABLE_STATUSES:
                    last_err = api_err
                    continue
                raise api_err from None
            except urllib.error.URLError as exc:
                last_err = exc
                if not retryable:
                    raise
                continue

        assert last_err is not None
        raise last_err

    def create_sandbox(
        self,
        *,
        profile: str = "pilot",
        image: str = "",
        idempotency_key: Optional[str] = None,
        wait: bool = False,
        poll_interval: float = 0.15,
        wait_timeout: float = 240.0,
    ) -> Sandbox:
        idem = idempotency_key or new_idempotency_key("sb")
        payload_dict: dict = {}
        if profile:
            payload_dict["profile"] = profile
        if image:
            payload_dict["image"] = image
        payload = payload_dict or None
        data = self._request_json("POST", "/v1/sandboxes", payload, idempotency_key=idem, retryable=True)
        assert data is not None
        sb = Sandbox.from_dict(data)
        if wait:
            return self.wait_sandbox_ready(sb.id, poll_interval=poll_interval, timeout=wait_timeout)
        return sb

    def get_sandbox(self, sandbox_id: str) -> Sandbox:
        data = self._request_json("GET", f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}", retryable=True)
        assert data is not None
        return Sandbox.from_dict(data)

    def wait_sandbox_ready(
        self,
        sandbox_id: str,
        *,
        poll_interval: float = 0.15,
        timeout: float = 60.0,
    ) -> Sandbox:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            sb = self.get_sandbox(sandbox_id)
            if sb.status == "ready":
                return sb
            if sb.status in ("export_only", "deleting", "deleted", "interrupted", "cleanup_failed"):
                raise RuntimeError(f"sandbox {sb.id} entered {sb.status} ({sb.failure_reason})")
            time.sleep(poll_interval)
        raise TimeoutError(f"sandbox {sandbox_id} did not become ready within {timeout}s")

    def delete_sandbox(self, sandbox_id: str, *, sync: bool = False) -> Optional[Sandbox]:
        path = f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}"
        if sync:
            path += "?sync=true"
        data = self._request_json("DELETE", path, retryable=True)
        return Sandbox.from_dict(data) if data is not None else None

    def start_command(
        self,
        sandbox_id: str,
        argv: List[str],
        *,
        cwd: str = "",
        timeout_seconds: int = 300,
        idempotency_key: Optional[str] = None,
    ) -> Command:
        if not argv or not argv[0]:
            raise ValueError("argv must be a non-empty list of strings")
        idem = idempotency_key or new_idempotency_key("cmd")
        payload: dict = {"argv": argv, "timeout_seconds": timeout_seconds}
        if cwd:
            payload["cwd"] = cwd
        data = self._request_json(
            "POST",
            f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/commands",
            payload,
            idempotency_key=idem,
            retryable=True,
        )
        assert data is not None
        return Command.from_dict(data)

    def get_command(self, sandbox_id: str, cmd_id: str) -> Command:
        path = f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/commands/{urllib.parse.quote(cmd_id, safe='')}"
        data = self._request_json("GET", path, retryable=True)
        assert data is not None
        return Command.from_dict(data)

    def read_output(
        self,
        sandbox_id: str,
        cmd_id: str,
        *,
        cursor: int = 0,
        limit: int = 65536,
    ) -> OutputPage:
        path = (
            f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/commands/"
            f"{urllib.parse.quote(cmd_id, safe='')}/output?cursor={cursor}&limit={limit}"
        )
        data = self._request_json("GET", path, retryable=True)
        assert data is not None
        return OutputPage.from_dict(data)

    def stream_output(
        self,
        sandbox_id: str,
        cmd_id: str,
        *,
        cursor: int = 0,
        poll_interval: float = 0.15,
        on_chunk: Optional[Callable[[OutputChunk], None]] = None,
    ) -> Tuple[Command, int, str, str]:
        """Resumes output from `cursor` until EOF and returns (Command, next_cursor, stdout, stderr)."""
        stdout_parts: List[str] = []
        stderr_parts: List[str] = []
        cur = cursor
        while True:
            page = self.read_output(sandbox_id, cmd_id, cursor=cur)
            for ch in page.chunks:
                if ch.stream == "stderr":
                    stderr_parts.append(ch.data)
                else:
                    stdout_parts.append(ch.data)
                if on_chunk is not None:
                    on_chunk(ch)
            cur = page.next_cursor
            if page.eof:
                cmd = self.get_command(sandbox_id, cmd_id)
                return cmd, cur, "".join(stdout_parts), "".join(stderr_parts)
            if not page.chunks:
                time.sleep(poll_interval)

    def upload_file(
        self,
        sandbox_id: str,
        remote_path: str,
        source: Union[bytes, os.PathLike, str],
        *,
        mode: Optional[str] = None,
    ) -> FileUploadResult:
        if isinstance(source, bytes):
            raw = source
            file_mode = mode or "0644"
        else:
            p = Path(source)
            raw = p.read_bytes()
            if mode is not None:
                file_mode = mode
            else:
                file_mode = "0755" if (p.stat().st_mode & 0o100) else "0644"

        url = f"{self.base_url}/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/files/{_encode_remote_path(remote_path)}"
        headers = {
            "Authorization": f"Bearer {self.token}",
            "Content-Type": "application/octet-stream",
            "Content-Length": str(len(raw)),
            "X-Execnox-File-Mode": file_mode,
        }
        req = urllib.request.Request(url, data=raw, headers=headers, method="PUT")
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                return FileUploadResult.from_dict(json.loads(resp.read().decode("utf-8")))
        except urllib.error.HTTPError as exc:
            raise _decode_error(exc.code, exc.read()) from None

    def download_file(
        self,
        sandbox_id: str,
        remote_path: str,
        *,
        dest_path: Optional[Union[os.PathLike, str]] = None,
    ) -> bytes:
        url = f"{self.base_url}/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/files/{_encode_remote_path(remote_path)}"
        req = urllib.request.Request(url, headers={"Authorization": f"Bearer {self.token}"}, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                data = resp.read()
        except urllib.error.HTTPError as exc:
            raise _decode_error(exc.code, exc.read()) from None

        if dest_path is not None:
            dest = Path(dest_path)
            dest.parent.mkdir(parents=True, exist_ok=True)
            tmp = dest.with_name(f".{dest.name}.execnox.tmp")
            tmp.write_bytes(data)
            tmp.replace(dest)
        return data

    def get_sandbox_usage(self, sandbox_id: str) -> dict:
        """Return reconciled usage and offline cost estimate for one sandbox."""
        data = self._request_json(
            "GET",
            f"/v1/sandboxes/{urllib.parse.quote(sandbox_id, safe='')}/usage",
            retryable=True,
        )
        assert data is not None
        return data

    def list_usage(self, *, limit: int = 100) -> dict:
        """Return reconciled usage ledger and offline cost summary across sandboxes."""
        data = self._request_json("GET", f"/v1/usage?limit={int(limit)}", retryable=True)
        assert data is not None
        return data
