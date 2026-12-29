#!/usr/bin/env python3
"""Standalone black-box HTTP, SSE, and security regression suite for InfoFlow.

Uses Python standard library ONLY (zero external dependencies).
Targets a live InfoFlow backend (`INFOFLOW_TEST_URL`, default http://127.0.0.1:18080)
and optional Nginx frontend (`INFOFLOW_FRONTEND_URL`, default http://127.0.0.1:13000).

Run via:
    python -m unittest discover -s tests/e2e -p "api_security_suite.py" -v
"""

from __future__ import annotations

import http.client
import json
import os
import queue
import socket
import threading
import time
import unittest
import urllib.parse
import uuid
from dataclasses import dataclass
from typing import Any


BASE_URL = os.environ.get("INFOFLOW_TEST_URL", "http://127.0.0.1:18080").rstrip("/")
FRONTEND_URL = os.environ.get("INFOFLOW_FRONTEND_URL", "http://127.0.0.1:13000").rstrip("/")
REQUIRE_FRONTEND = os.environ.get("INFOFLOW_REQUIRE_FRONTEND", "0").lower() in ("1", "true", "yes")


@dataclass
class HTTPResponse:
    status: int
    headers: dict[str, str]
    raw_headers: list[tuple[str, str]]
    body: bytes

    def json(self) -> Any:
        if not self.body:
            return None
        return json.loads(self.body.decode("utf-8"))

    def text(self) -> str:
        return self.body.decode("utf-8", errors="replace")

    def header(self, name: str, default: str = "") -> str:
        return self.headers.get(name.lower(), default)


def encode_multipart(
    fields: dict[str, str],
    files: dict[str, tuple[str, bytes, str]],
) -> tuple[bytes, str]:
    """Encode a multipart/form-data body using stdlib only."""
    boundary = f"----InfoFlowE2EBoundary{uuid.uuid4().hex}"
    chunks: list[bytes] = []

    for name, value in fields.items():
        chunks.append(f"--{boundary}\r\n".encode("ascii"))
        chunks.append(f'Content-Disposition: form-data; name="{name}"\r\n\r\n'.encode("utf-8"))
        chunks.append(value.encode("utf-8"))
        chunks.append(b"\r\n")

    for field_name, (filename, content, content_type) in files.items():
        chunks.append(f"--{boundary}\r\n".encode("ascii"))
        chunks.append(
            f'Content-Disposition: form-data; name="{field_name}"; filename="{filename}"\r\n'.encode("utf-8")
        )
        chunks.append(f"Content-Type: {content_type}\r\n\r\n".encode("ascii"))
        chunks.append(content)
        chunks.append(b"\r\n")

    chunks.append(f"--{boundary}--\r\n".encode("ascii"))
    return b"".join(chunks), f"multipart/form-data; boundary={boundary}"


class APIClient:
    """Minimal stdlib HTTP client with explicit cookie jar and CSRF/Bearer control."""

    def __init__(self, base_url: str, timeout: float = 15.0) -> None:
        self.base_url = base_url.rstrip("/")
        parsed = urllib.parse.urlsplit(self.base_url)
        self.scheme = parsed.scheme or "http"
        self.host = parsed.hostname or "127.0.0.1"
        self.port = parsed.port or (443 if self.scheme == "https" else 80)
        self.timeout = timeout
        self.cookies: dict[str, str] = {}
        self.bearer_token: str | None = None

    def _open_connection(self, timeout: float | None = None) -> http.client.HTTPConnection:
        t = self.timeout if timeout is None else timeout
        if self.scheme == "https":
            return http.client.HTTPSConnection(self.host, self.port, timeout=t)
        return http.client.HTTPConnection(self.host, self.port, timeout=t)

    def _update_cookies(self, raw_headers: list[tuple[str, str]]) -> None:
        for key, val in raw_headers:
            if key.lower() != "set-cookie":
                continue
            first_pair = val.split(";", 1)[0].strip()
            if "=" not in first_pair:
                continue
            cname, cval = first_pair.split("=", 1)
            cname = cname.strip()
            cval = cval.strip()
            lower_val = val.lower()
            if cval == "" or "max-age=0" in lower_val or "max-age=-1" in lower_val:
                self.cookies.pop(cname, None)
            else:
                self.cookies[cname] = cval

    def cookie_header(self) -> str:
        return "; ".join(f"{k}={v}" for k, v in self.cookies.items())

    def request(
        self,
        method: str,
        path: str,
        *,
        json_body: Any = None,
        raw_body: bytes | None = None,
        content_type: str | None = None,
        headers: dict[str, str] | None = None,
        csrf: bool = True,
        use_cookies: bool = True,
        use_bearer: bool = True,
        timeout: float | None = None,
    ) -> HTTPResponse:
        req_headers: dict[str, str] = {"Accept": "application/json"}
        body_bytes: bytes | None = raw_body

        if json_body is not None:
            body_bytes = json.dumps(json_body).encode("utf-8")
            req_headers["Content-Type"] = "application/json"
        elif content_type:
            req_headers["Content-Type"] = content_type

        if use_bearer and self.bearer_token:
            req_headers["Authorization"] = f"Bearer {self.bearer_token}"
        elif use_cookies and self.cookies:
            req_headers["Cookie"] = self.cookie_header()

        if csrf and method.upper() in ("POST", "PUT", "PATCH", "DELETE"):
            req_headers["X-Requested-With"] = "InfoFlow"

        if headers:
            for k, v in headers.items():
                if v is None:
                    req_headers.pop(k, None)
                else:
                    req_headers[k] = v

        conn = self._open_connection(timeout=timeout)
        try:
            conn.request(method.upper(), path, body=body_bytes, headers=req_headers)
            resp = conn.getresponse()
            raw_hdrs = list(resp.getheaders())
            data = resp.read()
        finally:
            conn.close()

        if use_cookies:
            self._update_cookies(raw_hdrs)

        hdr_map = {k.lower(): v for k, v in raw_hdrs}
        return HTTPResponse(status=resp.status, headers=hdr_map, raw_headers=raw_hdrs, body=data)

    def get(self, path: str, **kwargs: Any) -> HTTPResponse:
        return self.request("GET", path, **kwargs)

    def post(self, path: str, **kwargs: Any) -> HTTPResponse:
        return self.request("POST", path, **kwargs)

    def patch(self, path: str, **kwargs: Any) -> HTTPResponse:
        return self.request("PATCH", path, **kwargs)

    def delete(self, path: str, **kwargs: Any) -> HTTPResponse:
        return self.request("DELETE", path, **kwargs)


class SSEStreamReader:
    """Background stdlib SSE stream reader over http.client."""

    def __init__(self, client: APIClient, path: str) -> None:
        self.client = client
        self.path = path
        self.events: queue.Queue[dict[str, Any]] = queue.Queue()
        self.status: int | None = None
        self.content_type: str = ""
        self.connected = threading.Event()
        self.error: BaseException | None = None
        self._stop = threading.Event()
        self._conn: http.client.HTTPConnection | None = None
        self._thread = threading.Thread(target=self._run, daemon=True)

    def start(self, timeout: float = 8.0) -> None:
        self._thread.start()
        if not self.connected.wait(timeout=timeout):
            raise TimeoutError(f"Timed out opening SSE stream {self.path}")
        if self.error is not None:
            raise RuntimeError(f"SSE stream failed to connect: {self.error}") from self.error

    def close(self) -> None:
        self._stop.set()
        conn = self._conn
        if conn is not None:
            try:
                if conn.sock is not None:
                    try:
                        conn.sock.shutdown(socket.SHUT_RDWR)
                    except OSError:
                        pass
                conn.close()
            except OSError:
                pass
        self._thread.join(timeout=3.0)

    def wait_for(self, predicate, timeout: float = 8.0) -> tuple[dict[str, Any], list[dict[str, Any]]]:
        """Consume events until predicate(event) returns True; return (matched, all_seen)."""
        deadline = time.monotonic() + timeout
        seen: list[dict[str, Any]] = []
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError(f"Timed out waiting for SSE event. Seen so far: {seen}")
            try:
                ev = self.events.get(timeout=min(remaining, 0.25))
            except queue.Empty:
                continue
            seen.append(ev)
            if predicate(ev):
                return ev, seen

    def _run(self) -> None:
        headers: dict[str, str] = {"Accept": "text/event-stream"}
        if self.client.bearer_token:
            headers["Authorization"] = f"Bearer {self.client.bearer_token}"
        elif self.client.cookies:
            headers["Cookie"] = self.client.cookie_header()

        try:
            conn = self.client._open_connection(timeout=15.0)
            self._conn = conn
            conn.request("GET", self.path, headers=headers)
            resp = conn.getresponse()
            self.status = resp.status
            self.content_type = resp.getheader("Content-Type", "")
            self.connected.set()

            if resp.status != 200:
                return

            if conn.sock is not None:
                conn.sock.settimeout(0.5)

            event_name = "message"
            event_id = ""
            data_lines: list[str] = []

            while not self._stop.is_set():
                try:
                    raw_line = resp.fp.readline()
                except socket.timeout:
                    continue
                except OSError:
                    break

                if not raw_line:
                    break

                line = raw_line.decode("utf-8", errors="replace").rstrip("\r\n")
                if line == "":
                    if data_lines:
                        raw_data = "\n".join(data_lines)
                        try:
                            parsed = json.loads(raw_data)
                        except json.JSONDecodeError:
                            parsed = raw_data
                        self.events.put({"event": event_name, "id": event_id, "data": parsed})
                    event_name = "message"
                    event_id = ""
                    data_lines = []
                    continue

                if line.startswith(":"):
                    continue
                if line.startswith("event:"):
                    event_name = line[6:].strip()
                elif line.startswith("id:"):
                    event_id = line[3:].strip()
                elif line.startswith("data:"):
                    data_lines.append(line[5:].lstrip(" "))
        except BaseException as exc:  # noqa: BLE001
            self.error = exc
            self.connected.set()


class InfoFlowE2ESecuritySuite(unittest.TestCase):
    """End-to-end black-box API, RBAC, PM journey, SSE, SSRF, and Nginx proxy tests."""

    admin: APIClient
    guest: APIClient
    member: APIClient
    admin_email: str = "admin@e2e.infoflow.local"
    admin_password: str = "AdminPass!2026Strong"
    admin_user_id: str = ""
    admin_ws_id: str = ""
    public_proj_id: str = ""
    private_proj_id: str = ""
    guest_user_id: str = ""
    guest_ws_id: str = ""
    member_user_id: str = ""

    @classmethod
    def setUpClass(cls) -> None:
        cls.admin = APIClient(BASE_URL)
        cls.guest = APIClient(BASE_URL)
        cls.member = APIClient(BASE_URL)

        # Wait up to 30 seconds for backend /readyz to become healthy.
        deadline = time.monotonic() + 30.0
        last_err: str = ""
        while time.monotonic() < deadline:
            try:
                resp = cls.admin.get("/readyz")
                if resp.status == 200:
                    break
                last_err = f"HTTP {resp.status}: {resp.text()}"
            except OSError as exc:
                last_err = str(exc)
            time.sleep(0.5)
        else:
            raise RuntimeError(f"InfoFlow backend at {BASE_URL} did not become ready: {last_err}")

    def _assert_security_headers(self, resp: HTTPResponse, context: str = "") -> None:
        self.assertEqual(resp.header("x-content-type-options"), "nosniff", context)
        self.assertEqual(resp.header("x-frame-options"), "DENY", context)
        self.assertEqual(resp.header("referrer-policy"), "strict-origin-when-cross-origin", context)

    # ------------------------------------------------------------------
    # 1. Health, Readiness, Status & HTTP Security Headers
    # ------------------------------------------------------------------
    def test_01_health_status_and_security_headers(self) -> None:
        health = self.admin.get("/healthz")
        self.assertEqual(health.status, 200, health.text())
        self.assertEqual(health.json()["data"]["status"], "ok")
        self._assert_security_headers(health, "/healthz")
        self.assertTrue(health.header("x-request-id"), "X-Request-ID header must be set")

        ready = self.admin.get("/readyz")
        self.assertEqual(ready.status, 200, ready.text())
        rdata = ready.json()["data"]
        self.assertEqual(rdata["status"], "ok")
        self.assertTrue(rdata["postgres"])
        self.assertTrue(rdata["redis"])
        self.assertEqual(rdata["redis_mode"], "healthy")
        self._assert_security_headers(ready, "/readyz")

        status = self.admin.get("/api/v1/system/status")
        self.assertEqual(status.status, 200, status.text())
        sdata = status.json()["data"]
        self.assertEqual(sdata["name"], "InfoFlow")
        self.assertFalse(sdata["registration_open"])
        self._assert_security_headers(status, "/api/v1/system/status")

    # ------------------------------------------------------------------
    # 2. Setup Single-Use, Auth, Session Revocation, CSRF & PAT Boundaries
    # ------------------------------------------------------------------
    def test_02_setup_auth_revocation_csrf_and_pat_boundaries(self) -> None:
        cls = type(self)

        # 2a. First-run setup creates system admin + initial workspace.
        setup_resp = cls.admin.post(
            "/api/v1/auth/setup",
            json_body={
                "email": cls.admin_email,
                "name": "E2E System Admin",
                "password": cls.admin_password,
                "workspace_name": "E2E Primary Workspace",
                "workspace_slug": "e2e-primary",
            },
            csrf=False,
        )
        self.assertEqual(setup_resp.status, 201, f"Expected fresh stack for E2E setup; got {setup_resp.status}: {setup_resp.text()}")
        sdata = setup_resp.json()["data"]
        self.assertTrue(sdata["user"]["is_system_admin"])
        self.assertIn("infoflow_session", cls.admin.cookies)
        cls.admin_user_id = sdata["user"]["id"]
        cls.admin_ws_id = sdata["workspace"]["id"]

        # Verify system/status now reports initialized=True.
        st = cls.admin.get("/api/v1/system/status")
        self.assertEqual(st.status, 200)
        self.assertTrue(st.json()["data"]["initialized"])

        # 2b. Setup single-use enforcement (second setup -> 409 ALREADY_INITIALIZED).
        dup_setup = APIClient(BASE_URL).post(
            "/api/v1/auth/setup",
            json_body={
                "email": "attacker@e2e.local",
                "name": "Attacker",
                "password": "AttackerPassword123!",
            },
            csrf=False,
        )
        self.assertEqual(dup_setup.status, 409, dup_setup.text())
        self.assertEqual(dup_setup.json()["error"]["code"], "ALREADY_INITIALIZED")

        # Registration must remain closed.
        reg_resp = APIClient(BASE_URL).post(
            "/api/v1/auth/register",
            json_body={
                "email": "openreg@e2e.local",
                "name": "Open Reg",
                "password": "OpenRegPassword123!",
            },
            csrf=False,
        )
        self.assertEqual(reg_resp.status, 403, reg_resp.text())
        self.assertEqual(reg_resp.json()["error"]["code"], "REGISTRATION_DISABLED")

        # 2c. Cookie CSRF enforcement on unsafe mutations.
        no_csrf = cls.admin.post(
            "/api/v1/workspaces",
            json_body={"name": "Should Fail CSRF"},
            csrf=False,
        )
        self.assertEqual(no_csrf.status, 403, no_csrf.text())
        self.assertEqual(no_csrf.json()["error"]["code"], "CSRF_REJECTED")

        bad_origin = cls.admin.post(
            "/api/v1/workspaces",
            json_body={"name": "Should Fail Untrusted Origin"},
            csrf=False,
            headers={"Origin": "https://evil.example.invalid"},
        )
        self.assertEqual(bad_origin.status, 403, bad_origin.text())
        self.assertEqual(bad_origin.json()["error"]["code"], "CSRF_REJECTED")

        # Allowed CORS origin without X-Requested-With should succeed (same/allowed Origin).
        allowed_origin_ws = cls.admin.post(
            "/api/v1/workspaces",
            json_body={"name": "CSRF Origin Probe", "slug": "csrf-origin-probe"},
            csrf=False,
            headers={"Origin": "http://127.0.0.1:13000"},
        )
        self.assertEqual(allowed_origin_ws.status, 201, allowed_origin_ws.text())
        probe_ws_id = allowed_origin_ws.json()["data"]["id"]
        del_probe = cls.admin.delete(f"/api/v1/workspaces/{probe_ws_id}")
        self.assertEqual(del_probe.status, 204, del_probe.text())

        # 2d. Login, logout, and server-side session revocation.
        bad_login = APIClient(BASE_URL).post(
            "/api/v1/auth/login",
            json_body={"email": cls.admin_email, "password": "WrongPassword999!"},
            csrf=False,
        )
        self.assertEqual(bad_login.status, 401, bad_login.text())

        temp_client = APIClient(BASE_URL)
        login_resp = temp_client.post(
            "/api/v1/auth/login",
            json_body={"email": cls.admin_email, "password": cls.admin_password},
            csrf=False,
        )
        self.assertEqual(login_resp.status, 200, login_resp.text())
        stolen_cookie = temp_client.cookie_header()
        self.assertIn("infoflow_session=", stolen_cookie)

        # Verify session works before logout.
        me_before = APIClient(BASE_URL).get(
            "/api/v1/auth/me",
            use_cookies=False,
            headers={"Cookie": stolen_cookie},
        )
        self.assertEqual(me_before.status, 200, me_before.text())

        # Logout revokes session server-side.
        logout_resp = temp_client.post("/api/v1/auth/logout")
        self.assertEqual(logout_resp.status, 204, logout_resp.text())

        # Replaying the revoked session cookie MUST return 401.
        me_after = APIClient(BASE_URL).get(
            "/api/v1/auth/me",
            use_cookies=False,
            headers={"Cookie": stolen_cookie},
        )
        self.assertEqual(me_after.status, 401, f"Revoked session cookie was still accepted: {me_after.text()}")

        # 2e. Personal API Token (PAT) vs RequireSessionOnly middleware.
        pat_create = cls.admin.post(
            "/api/v1/tokens",
            json_body={"name": "e2e-ci-token", "expires_in_days": 7},
        )
        self.assertEqual(pat_create.status, 201, pat_create.text())
        pat_data = pat_create.json()["data"]
        raw_pat = pat_data["token"]
        pat_id = pat_data["item"]["id"]
        self.assertTrue(raw_pat.startswith("if_pat_"), f"Unexpected PAT prefix: {raw_pat[:10]}")

        pat_client = APIClient(BASE_URL)
        pat_client.bearer_token = raw_pat

        # PAT works on read routes and PM issue routes (without CSRF header).
        self.assertEqual(pat_client.get("/api/v1/auth/me").status, 200)
        projs = pat_client.get(f"/api/v1/workspaces/{cls.admin_ws_id}/projects")
        self.assertEqual(projs.status, 200, projs.text())
        default_proj_id = projs.json()["data"][0]["id"]

        pat_issue = pat_client.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{default_proj_id}/issues",
            json_body={"title": "Created via PAT", "priority": "low"},
            csrf=False,
        )
        self.assertEqual(pat_issue.status, 201, pat_issue.text())
        pat_issue_id = pat_issue.json()["data"]["id"]
        self.assertEqual(
            pat_client.delete(
                f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{default_proj_id}/issues/{pat_issue_id}",
                csrf=False,
            ).status,
            204,
        )

        # PAT MUST be rejected with 403 SESSION_REQUIRED on RequireSessionOnly routes.
        session_only_checks = [
            ("GET", "/api/v1/tokens", None),
            ("POST", "/api/v1/tokens", {"name": "nested-pat"}),
            ("POST", "/api/v1/auth/password", {"current_password": cls.admin_password, "new_password": "NewPassword!2026"}),
            ("POST", "/api/v1/admin/backups", {"note": "pat-denied"}),
            ("DELETE", f"/api/v1/workspaces/{cls.admin_ws_id}", None),
        ]
        for method, path, body in session_only_checks:
            resp = pat_client.request(method, path, json_body=body, csrf=False)
            self.assertEqual(resp.status, 403, f"PAT should be rejected on {method} {path}: {resp.text()}")
            self.assertEqual(
                resp.json()["error"]["code"],
                "SESSION_REQUIRED",
                f"Expected SESSION_REQUIRED on {method} {path}, got {resp.text()}",
            )

        # Revoke PAT via interactive session and verify it stops working.
        self.assertEqual(cls.admin.delete(f"/api/v1/tokens/{pat_id}").status, 204)
        self.assertEqual(pat_client.get("/api/v1/auth/me").status, 401)

    # ------------------------------------------------------------------
    # 3. Multi-User RBAC & Multi-Tenant Isolation
    # ------------------------------------------------------------------
    def test_03_multi_user_rbac_and_tenant_isolation(self) -> None:
        cls = type(self)

        # Admin creates one public project and one private project in primary workspace.
        pub_resp = cls.admin.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/projects",
            json_body={"name": "Public Board", "identifier": "PUB", "is_private": False},
        )
        self.assertEqual(pub_resp.status, 201, pub_resp.text())
        cls.public_proj_id = pub_resp.json()["data"]["id"]

        priv_resp = cls.admin.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/projects",
            json_body={"name": "Secret Vault", "identifier": "SEC", "is_private": True},
        )
        self.assertEqual(priv_resp.status, 201, priv_resp.text())
        cls.private_proj_id = priv_resp.json()["data"]["id"]

        # Admin creates an issue in public project to verify guest read-only behavior.
        seed_issue = cls.admin.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}/issues",
            json_body={"title": "Seed Public Issue", "priority": "medium"},
        )
        self.assertEqual(seed_issue.status, 201, seed_issue.text())
        seed_issue_id = seed_issue.json()["data"]["id"]

        # Admin invites a guest scoped strictly to public_proj_id.
        guest_inv_resp = cls.admin.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/invites",
            json_body={"role": "guest", "project_ids": [cls.public_proj_id], "max_uses": 1},
        )
        self.assertEqual(guest_inv_resp.status, 201, guest_inv_resp.text())
        guest_inv_token = guest_inv_resp.json()["data"]["token"]

        preview = APIClient(BASE_URL).get(f"/api/v1/invites/{guest_inv_token}")
        self.assertEqual(preview.status, 200, preview.text())
        self.assertEqual(preview.json()["data"]["role"], "guest")

        accept_guest = cls.guest.post(
            f"/api/v1/invites/{guest_inv_token}/accept",
            json_body={
                "name": "Guest Viewer",
                "email": "guest@e2e.infoflow.local",
                "password": "GuestPass!2026Strong",
            },
            csrf=False,
        )
        self.assertEqual(accept_guest.status, 200, accept_guest.text())
        self.assertEqual(accept_guest.json()["data"]["role"], "guest")
        cls.guest_user_id = accept_guest.json()["data"]["user"]["id"]

        # Verify guest is NOT system admin.
        guest_me = cls.guest.get("/api/v1/auth/me")
        self.assertEqual(guest_me.status, 200)
        self.assertFalse(guest_me.json()["data"]["is_system_admin"])

        # Guest CAN read assigned public project and its issues, but CANNOT mutate issues or comments.
        guest_proj = cls.guest.get(f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}")
        self.assertEqual(guest_proj.status, 200, guest_proj.text())
        self.assertTrue(guest_proj.json()["data"]["access"]["can_read"])
        self.assertFalse(guest_proj.json()["data"]["access"]["can_write"])

        self.assertEqual(
            cls.guest.post(
                f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}/issues",
                json_body={"title": "Guest Illegal Issue"},
            ).status,
            403,
        )
        self.assertEqual(
            cls.guest.patch(
                f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}/issues/{seed_issue_id}",
                json_body={"title": "Guest Illegal Edit"},
            ).status,
            403,
        )
        self.assertEqual(
            cls.guest.post(
                f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}/issues/{seed_issue_id}/comments",
                json_body={"body": "Guest Illegal Comment"},
            ).status,
            403,
        )

        # Guest CANNOT see unassigned private project, CANNOT see other workspace members, CANNOT access nodes.
        self.assertEqual(
            cls.guest.get(f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.private_proj_id}").status,
            404,
        )
        guest_members = cls.guest.get(f"/api/v1/workspaces/{cls.admin_ws_id}/members")
        self.assertEqual(guest_members.status, 200)
        self.assertEqual(len(guest_members.json()["data"]), 1)
        self.assertEqual(guest_members.json()["data"][0]["user_id"], cls.guest_user_id)
        self.assertEqual(cls.guest.get(f"/api/v1/workspaces/{cls.admin_ws_id}/nodes").status, 403)

        # Guest creates their OWN workspace where they are workspace OWNER, yet still non-is_system_admin.
        guest_ws_resp = cls.guest.post(
            "/api/v1/workspaces",
            json_body={"name": "Guest Private Tenant", "slug": "guest-tenant"},
        )
        self.assertEqual(guest_ws_resp.status, 201, guest_ws_resp.text())
        self.assertEqual(guest_ws_resp.json()["data"]["role"], "owner")
        cls.guest_ws_id = guest_ws_resp.json()["data"]["id"]

        # Even as workspace OWNER, non-system-admin MUST get 403 ADMIN_REQUIRED on system-level endpoints.
        adm_overview = cls.guest.get("/api/v1/admin/overview")
        self.assertEqual(adm_overview.status, 403, adm_overview.text())
        self.assertEqual(adm_overview.json()["error"]["code"], "ADMIN_REQUIRED")

        rel_body, rel_ct = encode_multipart(
            {"version": "9.9.9", "os": "linux", "arch": "amd64"},
            {"binary": ("fake-agent", b"ELF-dummy", "application/octet-stream")},
        )
        rel_upload = cls.guest.post(
            f"/api/v1/workspaces/{cls.guest_ws_id}/nodes/releases",
            raw_body=rel_body,
            content_type=rel_ct,
        )
        self.assertEqual(rel_upload.status, 403, rel_upload.text())
        self.assertEqual(rel_upload.json()["error"]["code"], "ADMIN_REQUIRED")

        # Cross-workspace IDOR: guest creates a project + issue in their tenant; admin (non-member) gets 404.
        gproj = cls.guest.post(
            f"/api/v1/workspaces/{cls.guest_ws_id}/projects",
            json_body={"name": "Tenant Only", "identifier": "TEN"},
        )
        self.assertEqual(gproj.status, 201, gproj.text())
        gproj_id = gproj.json()["data"]["id"]
        gissue = cls.guest.post(
            f"/api/v1/workspaces/{cls.guest_ws_id}/projects/{gproj_id}/issues",
            json_body={"title": "Tenant Secret Issue"},
        )
        self.assertEqual(gissue.status, 201, gissue.text())
        gissue_id = gissue.json()["data"]["id"]

        for idor_path in (
            f"/api/v1/workspaces/{cls.guest_ws_id}",
            f"/api/v1/workspaces/{cls.guest_ws_id}/projects",
            f"/api/v1/workspaces/{cls.guest_ws_id}/projects/{gproj_id}/issues/{gissue_id}",
        ):
            r = cls.admin.get(idor_path)
            self.assertIn(r.status, (403, 404), f"Cross-workspace IDOR leaked on {idor_path}: {r.status} {r.text()}")

        # Invite a regular member into admin_ws_id to verify member permissions & later SSE filtering.
        mem_inv = cls.admin.post(
            f"/api/v1/workspaces/{cls.admin_ws_id}/invites",
            json_body={"role": "member", "max_uses": 1},
        )
        self.assertEqual(mem_inv.status, 201, mem_inv.text())
        mem_accept = cls.member.post(
            f"/api/v1/invites/{mem_inv.json()['data']['token']}/accept",
            json_body={
                "name": "Regular Member",
                "email": "member@e2e.infoflow.local",
                "password": "MemberPass!2026Strong",
            },
            csrf=False,
        )
        self.assertEqual(mem_accept.status, 200, mem_accept.text())
        cls.member_user_id = mem_accept.json()["data"]["user"]["id"]

        # Member can read/write public project, cannot see private project, cannot delete public project or hit admin.
        self.assertEqual(
            cls.member.get(f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.private_proj_id}").status,
            404,
        )
        self.assertEqual(
            cls.member.delete(f"/api/v1/workspaces/{cls.admin_ws_id}/projects/{cls.public_proj_id}").status,
            403,
        )
        self.assertEqual(cls.member.get("/api/v1/admin/overview").status, 403)
        self.assertIn(cls.member.get(f"/api/v1/workspaces/{cls.guest_ws_id}").status, (403, 404))

    # ------------------------------------------------------------------
    # 4. Core PM Business Journey
    # ------------------------------------------------------------------
    def test_04_core_pm_business_journey(self) -> None:
        cls = type(self)
        ws_id = cls.admin_ws_id

        # Project creation
        proj_resp = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects",
            json_body={"name": "E2E Engineering", "identifier": "ENG", "description": "Full PM journey"},
        )
        self.assertEqual(proj_resp.status, 201, proj_resp.text())
        proj_id = proj_resp.json()["data"]["id"]

        # Create custom state + label
        state_resp = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/states",
            json_body={"name": "QA Verification", "state_group": "started", "color": "#8b5cf6"},
        )
        self.assertEqual(state_resp.status, 201, state_resp.text())
        qa_state_id = state_resp.json()["data"]["id"]

        label_resp = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/labels",
            json_body={"name": "e2e-regression", "color": "#10b981"},
        )
        self.assertEqual(label_resp.status, 201, label_resp.text())
        label_id = label_resp.json()["data"]["id"]

        # Issue CRUD + hierarchy + Parent-Cycle 400 rejection
        search_token = f"SearchNeedle{uuid.uuid4().hex[:8]}"
        issue_a = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues",
            json_body={
                "title": f"Root Epic {search_token}",
                "description": "Primary issue for E2E journey",
                "priority": "high",
                "estimate": 5,
                "due_date": "2026-12-31",
                "label_ids": [label_id],
            },
        )
        self.assertEqual(issue_a.status, 201, issue_a.text())
        issue_a_data = issue_a.json()["data"]
        issue_a_id = issue_a_data["id"]
        self.assertEqual(issue_a_data["identifier"], "ENG-1")

        issue_b = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues",
            json_body={"title": "Child Task", "parent_id": issue_a_id, "priority": "medium"},
        )
        self.assertEqual(issue_b.status, 201, issue_b.text())
        issue_b_id = issue_b.json()["data"]["id"]

        issue_c = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues",
            json_body={"title": "Grandchild Task", "parent_id": issue_b_id, "priority": "low"},
        )
        self.assertEqual(issue_c.status, 201, issue_c.text())
        issue_c_id = issue_c.json()["data"]["id"]

        # Self-parent must fail with 400.
        self_parent = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}",
            json_body={"parent_id": issue_a_id},
        )
        self.assertEqual(self_parent.status, 400, self_parent.text())
        self.assertEqual(self_parent.json()["error"]["code"], "INVALID_PARENT")

        # Transitive cycle A -> C (where C -> B -> A) must fail with 400 PARENT_CYCLE.
        cycle_parent = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}",
            json_body={"parent_id": issue_c_id},
        )
        self.assertEqual(cycle_parent.status, 400, cycle_parent.text())
        self.assertEqual(cycle_parent.json()["error"]["code"], "PARENT_CYCLE")

        # Issue Update + Move
        upd = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}",
            json_body={"priority": "urgent"},
        )
        self.assertEqual(upd.status, 200, upd.text())
        self.assertEqual(upd.json()["data"]["priority"], "urgent")

        mv = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}/move",
            json_body={"state_id": qa_state_id},
        )
        self.assertEqual(mv.status, 200, mv.text())
        self.assertEqual(mv.json()["data"]["state_id"], qa_state_id)
        self.assertTrue(mv.json()["data"]["position"])

        # Comment CRUD + Activities
        cmt = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}/comments",
            json_body={"body": "Initial E2E comment"},
        )
        self.assertEqual(cmt.status, 201, cmt.text())
        cmt_id = cmt.json()["data"]["id"]

        cmt_upd = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}/comments/{cmt_id}",
            json_body={"body": "Updated E2E comment"},
        )
        self.assertEqual(cmt_upd.status, 200, cmt_upd.text())
        self.assertEqual(cmt_upd.json()["data"]["body"], "Updated E2E comment")

        acts = cls.admin.get(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}/activities")
        self.assertEqual(acts.status, 200, acts.text())
        actions = {a["action"] for a in acts.json()["data"]}
        self.assertTrue({"issue.created", "state.changed", "comment.created"}.issubset(actions))

        self.assertEqual(
            cls.admin.delete(
                f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_a_id}/comments/{cmt_id}"
            ).status,
            204,
        )

        # Cycle CRUD + attach/detach
        cyc = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/cycles",
            json_body={
                "name": "Sprint E2E-1",
                "start_date": "2026-01-01",
                "end_date": "2026-01-14",
                "status": "active",
            },
        )
        self.assertEqual(cyc.status, 201, cyc.text())
        cyc_id = cyc.json()["data"]["id"]

        cyc_add = cls.admin.post(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/cycles/{cyc_id}/issues/{issue_a_id}")
        self.assertEqual(cyc_add.status, 200, cyc_add.text())
        self.assertEqual(cyc_add.json()["data"]["total_issues"], 1)

        cyc_rm = cls.admin.delete(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/cycles/{cyc_id}/issues/{issue_a_id}")
        self.assertEqual(cyc_rm.status, 200, cyc_rm.text())
        self.assertEqual(cyc_rm.json()["data"]["total_issues"], 0)

        cyc_upd = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/cycles/{cyc_id}",
            json_body={"status": "completed"},
        )
        self.assertEqual(cyc_upd.status, 200, cyc_upd.text())
        self.assertEqual(cls.admin.delete(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/cycles/{cyc_id}").status, 200)

        # Module CRUD + attach/detach
        mod = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/modules",
            json_body={
                "name": "Core Module E2E",
                "status": "in_progress",
                "lead_id": cls.admin_user_id,
                "start_date": "2026-01-01",
                "target_date": "2026-03-01",
            },
        )
        self.assertEqual(mod.status, 201, mod.text())
        mod_id = mod.json()["data"]["id"]

        mod_add = cls.admin.post(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/modules/{mod_id}/issues/{issue_a_id}")
        self.assertEqual(mod_add.status, 200, mod_add.text())
        self.assertEqual(mod_add.json()["data"]["total_issues"], 1)

        mod_rm = cls.admin.delete(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/modules/{mod_id}/issues/{issue_a_id}")
        self.assertEqual(mod_rm.status, 200, mod_rm.text())
        self.assertEqual(mod_rm.json()["data"]["total_issues"], 0)

        mod_upd = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/modules/{mod_id}",
            json_body={"status": "completed"},
        )
        self.assertEqual(mod_upd.status, 200, mod_upd.text())
        self.assertEqual(cls.admin.delete(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/modules/{mod_id}").status, 200)

        # Page hierarchy + Parent-Cycle 400 rejection
        p1 = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/pages",
            json_body={
                "title": f"Architecture Spec {search_token}",
                "content": f"Document body containing {search_token}.",
            },
        )
        self.assertEqual(p1.status, 201, p1.text())
        p1_id = p1.json()["data"]["id"]

        p2 = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/pages",
            json_body={"title": "Child Spec", "parent_id": p1_id, "content": "Nested page"},
        )
        self.assertEqual(p2.status, 201, p2.text())
        p2_id = p2.json()["data"]["id"]

        p_cycle = cls.admin.patch(
            f"/api/v1/workspaces/{ws_id}/pages/{p1_id}",
            json_body={"parent_id": p2_id},
        )
        self.assertEqual(p_cycle.status, 400, p_cycle.text())
        self.assertEqual(p_cycle.json()["error"]["code"], "INVALID_PARENT")

        # Attachment upload + signed URL download + tampered signature rejection + delete
        payload_bytes = b"InfoFlow attachment payload 0123456789abcdef\n"
        mp_body, mp_ct = encode_multipart(
            {"issue_id": issue_a_id},
            {"file": ("report.txt", payload_bytes, "text/plain")},
        )
        att_up = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/attachments",
            raw_body=mp_body,
            content_type=mp_ct,
        )
        self.assertEqual(att_up.status, 201, att_up.text())
        att_id = att_up.json()["data"]["id"]

        sign_resp = cls.admin.post(f"/api/v1/workspaces/{ws_id}/attachments/{att_id}/sign")
        self.assertEqual(sign_resp.status, 200, sign_resp.text())
        signed_url = sign_resp.json()["data"]["url"]

        # Anonymous download with valid signature succeeds.
        anon = APIClient(BASE_URL)
        dl_ok = anon.get(signed_url)
        self.assertEqual(dl_ok.status, 200, dl_ok.text())
        self.assertEqual(dl_ok.body, payload_bytes)
        self.assertEqual(dl_ok.header("x-content-type-options"), "nosniff")

        # Tampered signature MUST be rejected with 401 when anonymous.
        parsed_sig = urllib.parse.urlsplit(signed_url)
        qparams = urllib.parse.parse_qs(parsed_sig.query)
        orig_sig = qparams["sig"][0]
        tampered_sig = ("0" if orig_sig[0] != "0" else "1") + orig_sig[1:]
        tampered_url = f"{parsed_sig.path}?exp={qparams['exp'][0]}&sig={tampered_sig}"
        dl_tampered = anon.get(tampered_url)
        self.assertEqual(dl_tampered.status, 401, dl_tampered.text())

        # Active markup (SVG) upload must be neutralized on download.
        svg_body, svg_ct = encode_multipart(
            {"issue_id": issue_a_id},
            {"file": ("xss.svg", b'<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>', "image/svg+xml")},
        )
        svg_up = cls.admin.post(f"/api/v1/workspaces/{ws_id}/attachments", raw_body=svg_body, content_type=svg_ct)
        self.assertEqual(svg_up.status, 201, svg_up.text())
        svg_id = svg_up.json()["data"]["id"]
        svg_dl = cls.admin.get(f"/api/v1/workspaces/{ws_id}/attachments/{svg_id}")
        self.assertEqual(svg_dl.status, 200)
        self.assertEqual(svg_dl.header("content-type"), "application/octet-stream")
        self.assertIn("attachment", svg_dl.header("content-disposition").lower())
        self.assertEqual(cls.admin.delete(f"/api/v1/workspaces/{ws_id}/attachments/{svg_id}").status, 200)

        # Delete attachment and confirm it is gone.
        self.assertEqual(cls.admin.delete(f"/api/v1/workspaces/{ws_id}/attachments/{att_id}").status, 200)
        self.assertEqual(anon.get(signed_url).status, 404)

        # Global search finds both the issue and workspace page.
        search = cls.admin.get(f"/api/v1/workspaces/{ws_id}/search?q={urllib.parse.quote(search_token)}")
        self.assertEqual(search.status, 200, search.text())
        sres = search.json()["data"]
        self.assertTrue(any(it["id"] == issue_a_id for it in sres["issues"]), f"Issue missing from search: {sres}")
        self.assertTrue(any(pg["id"] == p1_id for pg in sres["pages"]), f"Page missing from search: {sres}")

        # Guest searching same query must NOT see workspace-level page or unassigned ENG project issue.
        gsearch = cls.guest.get(f"/api/v1/workspaces/{ws_id}/search?q={urllib.parse.quote(search_token)}")
        self.assertEqual(gsearch.status, 200, gsearch.text())
        self.assertEqual(gsearch.json()["data"]["issues"], [])
        self.assertEqual(gsearch.json()["data"]["pages"], [])

        # Delete leaf issue cleanly.
        self.assertEqual(
            cls.admin.delete(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_c_id}").status,
            204,
        )
        self.assertEqual(
            cls.admin.get(f"/api/v1/workspaces/{ws_id}/projects/{proj_id}/issues/{issue_c_id}").status,
            404,
        )

    # ------------------------------------------------------------------
    # 5. Realtime SSE Stream & Guest Event ACL Filtering
    # ------------------------------------------------------------------
    def test_05_realtime_sse_stream_and_guest_acl_filtering(self) -> None:
        cls = type(self)
        ws_id = cls.admin_ws_id
        sse_path = f"/api/v1/workspaces/{ws_id}/events"

        admin_stream = SSEStreamReader(cls.admin, sse_path)
        guest_stream = SSEStreamReader(cls.guest, sse_path)
        try:
            admin_stream.start()
            guest_stream.start()

            self.assertEqual(admin_stream.status, 200)
            self.assertIn("text/event-stream", admin_stream.content_type.lower())
            self.assertEqual(guest_stream.status, 200)
            self.assertIn("text/event-stream", guest_stream.content_type.lower())

            # Wait for both streams to emit their initial `resync` event (guarantees subscription is registered).
            admin_stream.wait_for(lambda e: e["event"] == "resync", timeout=8.0)
            guest_stream.wait_for(lambda e: e["event"] == "resync", timeout=8.0)

            # 1) Restricted events (must reach admin, MUST NOT reach guest):
            #    - workspace-level page.created
            #    - private project issue.created
            #    - other user's member.updated
            ws_page = cls.admin.post(
                f"/api/v1/workspaces/{ws_id}/pages",
                json_body={"title": "SSE Secret Workspace Page", "content": "hidden from guest"},
            )
            self.assertEqual(ws_page.status, 201, ws_page.text())
            ws_page_id = ws_page.json()["data"]["id"]

            priv_issue = cls.admin.post(
                f"/api/v1/workspaces/{ws_id}/projects/{cls.private_proj_id}/issues",
                json_body={"title": "SSE Secret Private Issue"},
            )
            self.assertEqual(priv_issue.status, 201, priv_issue.text())
            priv_issue_id = priv_issue.json()["data"]["id"]

            mem_upd = cls.admin.patch(
                f"/api/v1/workspaces/{ws_id}/members/{cls.member_user_id}",
                json_body={"role": "admin"},
            )
            self.assertEqual(mem_upd.status, 200, mem_upd.text())

            # 2) Causal barrier: issue.created in guest's assigned public project.
            pub_issue = cls.admin.post(
                f"/api/v1/workspaces/{ws_id}/projects/{cls.public_proj_id}/issues",
                json_body={"title": "SSE Visible Public Issue"},
            )
            self.assertEqual(pub_issue.status, 201, pub_issue.text())
            pub_issue_id = pub_issue.json()["data"]["id"]

            # Admin receives all events up to and including pub_issue_id.
            _, admin_seen = admin_stream.wait_for(
                lambda e: (
                    e["event"] == "update"
                    and isinstance(e["data"], dict)
                    and e["data"].get("type") == "issue.created"
                    and e["data"].get("entity_id") == pub_issue_id
                ),
                timeout=8.0,
            )
            admin_types_entities = {
                (e["data"].get("type"), e["data"].get("entity_id"))
                for e in admin_seen
                if e["event"] == "update" and isinstance(e["data"], dict)
            }
            self.assertIn(("page.created", ws_page_id), admin_types_entities)
            self.assertIn(("issue.created", priv_issue_id), admin_types_entities)
            self.assertIn(("member.updated", cls.member_user_id), admin_types_entities)
            self.assertIn(("issue.created", pub_issue_id), admin_types_entities)

            # Guest receives pub_issue_id (proving stream is live past the barrier)
            # and MUST NOT have received any page.*, node.*, other-user member.*, or private project events.
            matched_guest, guest_seen = guest_stream.wait_for(
                lambda e: (
                    e["event"] == "update"
                    and isinstance(e["data"], dict)
                    and e["data"].get("type") == "issue.created"
                    and e["data"].get("entity_id") == pub_issue_id
                ),
                timeout=8.0,
            )
            self.assertEqual(matched_guest["data"]["project_id"], cls.public_proj_id)

            for ev in guest_seen:
                if ev["event"] != "update" or not isinstance(ev["data"], dict):
                    continue
                ev_type = str(ev["data"].get("type", ""))
                self.assertFalse(ev_type.startswith("page."), f"Guest SSE leaked page event: {ev}")
                self.assertFalse(ev_type.startswith("node."), f"Guest SSE leaked node event: {ev}")
                if ev_type.startswith("member."):
                    self.assertEqual(
                        ev["data"].get("entity_id"),
                        cls.guest_user_id,
                        f"Guest SSE leaked other user's member event: {ev}",
                    )
                self.assertNotEqual(
                    ev["data"].get("project_id"),
                    cls.private_proj_id,
                    f"Guest SSE leaked private project event: {ev}",
                )
        finally:
            admin_stream.close()
            guest_stream.close()

    # ------------------------------------------------------------------
    # 6. Node Security, SSRF Protection & Admin Backup Path Traversal
    # ------------------------------------------------------------------
    def test_06_node_security_ssrf_and_backup_path_traversal(self) -> None:
        cls = type(self)
        ws_id = cls.admin_ws_id

        # 6a. /api/v1/agent/install.sh returns clean LF-only script with master URL injected.
        script_resp = APIClient(BASE_URL).get("/api/v1/agent/install.sh")
        self.assertEqual(script_resp.status, 200, script_resp.text())
        self.assertIn("text/x-shellscript", script_resp.header("content-type").lower())
        self.assertNotIn(b"\r", script_resp.body, "Served install.sh must have 0 CR bytes")
        script_text = script_resp.text()
        self.assertTrue(script_text.startswith("#!/usr/bin/env bash\n"))
        self.assertNotIn("__DEFAULT_MASTER_URL__", script_text)

        # 6b. Bogus and revoked auth codes are rejected on /api/v1/agent/enroll.
        bogus_enroll = APIClient(BASE_URL).post(
            "/api/v1/agent/enroll",
            json_body={"auth_code": "ifac_bogus_code_0123456789abcdef", "name": "bogus-node"},
            csrf=False,
        )
        self.assertEqual(bogus_enroll.status, 403, bogus_enroll.text())
        self.assertEqual(bogus_enroll.json()["error"]["code"], "INVALID_AUTH_CODE")

        code_create = cls.admin.post(
            f"/api/v1/workspaces/{ws_id}/nodes/auth-codes",
            json_body={"label": "E2E Revoke Check", "max_uses": 1, "expires_in_hours": 1},
        )
        self.assertEqual(code_create.status, 201, code_create.text())
        code_id = code_create.json()["data"]["auth_code"]["id"]
        raw_code = code_create.json()["data"]["code"]

        self.assertEqual(cls.admin.delete(f"/api/v1/workspaces/{ws_id}/nodes/auth-codes/{code_id}").status, 204)

        revoked_enroll = APIClient(BASE_URL).post(
            "/api/v1/agent/enroll",
            json_body={"auth_code": raw_code, "name": "revoked-node"},
            csrf=False,
        )
        self.assertEqual(revoked_enroll.status, 403, revoked_enroll.text())
        self.assertEqual(revoked_enroll.json()["error"]["code"], "AUTH_CODE_REVOKED")

        # 6c. Alert rule webhook SSRF validation rejects loopback, IMDS, RFC1918, and non-HTTP schemes.
        blocked_webhooks = [
            "http://127.0.0.1:8080/hook",
            "http://[::1]:8080/hook",
            "http://169.254.169.254/latest/meta-data/",
            "http://10.0.0.1/internal",
            "http://192.168.1.1/admin",
            "file:///etc/passwd",
        ]
        for bad_url in blocked_webhooks:
            resp = cls.admin.post(
                f"/api/v1/workspaces/{ws_id}/nodes/alerts/rules",
                json_body={
                    "name": "SSRF Probe",
                    "metric": "cpu",
                    "operator": "gt",
                    "threshold": 90,
                    "webhook_url": bad_url,
                },
            )
            self.assertEqual(resp.status, 400, f"SSRF webhook URL should be rejected: {bad_url} -> {resp.text()}")
            self.assertEqual(resp.json()["error"]["code"], "INVALID_WEBHOOK")

        # 6d. Admin overview + backup lifecycle + backup path traversal rejection.
        overview = cls.admin.get("/api/v1/admin/overview")
        self.assertEqual(overview.status, 200, overview.text())
        odata = overview.json()["data"]
        self.assertIn("database", odata)
        self.assertIn("migrations", odata)
        self.assertIn("backup", odata)

        # Create, verify, and clean up a real backup archive.
        b_create = cls.admin.post("/api/v1/admin/backups", json_body={"note": "e2e-check"})
        self.assertEqual(b_create.status, 201, b_create.text())
        backup_id = b_create.json()["data"]["id"]

        b_verify = cls.admin.post(f"/api/v1/admin/backups/{backup_id}/verify")
        self.assertEqual(b_verify.status, 200, b_verify.text())
        self.assertTrue(b_verify.json()["data"]["valid"])

        self.assertEqual(cls.admin.delete(f"/api/v1/admin/backups/{backup_id}").status, 204)

        # Path traversal probes against download, verify, and delete must all be rejected (never 200).
        traversal_ids = [
            "..%2F..%2Fetc%2Fpasswd",
            "..%2F..%2Fetc%2Fpasswd.tar.gz",
            "..%5C..%5Cetc%5Cpasswd.tar.gz",
            "..%2Finfoflow.tar.gz",
        ]
        for bad_id in traversal_ids:
            dl = cls.admin.get(f"/api/v1/admin/backups/{bad_id}/download")
            self.assertIn(dl.status, (400, 404), f"Backup download traversal not rejected for {bad_id}: {dl.status}")
            self.assertNotIn(b"root:x:0:0:", dl.body)

            ver = cls.admin.post(f"/api/v1/admin/backups/{bad_id}/verify")
            self.assertIn(ver.status, (400, 404), f"Backup verify traversal not rejected for {bad_id}: {ver.status}")

            rem = cls.admin.delete(f"/api/v1/admin/backups/{bad_id}")
            self.assertIn(rem.status, (400, 404), f"Backup delete traversal not rejected for {bad_id}: {rem.status}")

    # ------------------------------------------------------------------
    # 7. Nginx Frontend SPA, /theme-init.js & Reverse Proxy
    # ------------------------------------------------------------------
    def test_07_frontend_nginx_spa_and_api_proxy(self) -> None:
        fe = APIClient(FRONTEND_URL, timeout=8.0)
        try:
            root_resp = fe.get("/")
        except OSError as exc:
            if REQUIRE_FRONTEND:
                self.fail(f"INFOFLOW_REQUIRE_FRONTEND is set, but {FRONTEND_URL} is unreachable: {exc}")
            self.skipTest(f"Frontend {FRONTEND_URL} not reachable (backend-only mode): {exc}")

        self.assertEqual(root_resp.status, 200, root_resp.text())
        self.assertIn("text/html", root_resp.header("content-type").lower())
        self.assertIn('<div id="root">', root_resp.text())
        self.assertIn("/theme-init.js", root_resp.text())
        self._assert_security_headers(root_resp, "frontend /")

        # /theme-init.js MUST be served as JavaScript, not rewritten to index.html.
        theme_js = fe.get("/theme-init.js")
        self.assertEqual(theme_js.status, 200, theme_js.text())
        self.assertIn("javascript", theme_js.header("content-type").lower())
        self.assertIn("infoflow-theme", theme_js.text())
        self.assertNotIn("<!doctype html>", theme_js.text().lower())

        # Client-side SPA route falls back to index.html with 200.
        spa_route = fe.get("/workspaces/e2e-primary/issues")
        self.assertEqual(spa_route.status, 200)
        self.assertIn("text/html", spa_route.header("content-type").lower())
        self.assertIn('<div id="root">', spa_route.text())

        # Nginx reverse-proxies /api/v1/system/status and /healthz cleanly to backend-test.
        api_proxy = fe.get("/api/v1/system/status")
        self.assertEqual(api_proxy.status, 200, api_proxy.text())
        self.assertIn("application/json", api_proxy.header("content-type").lower())
        self.assertEqual(api_proxy.json()["data"]["name"], "InfoFlow")

        health_proxy = fe.get("/healthz")
        self.assertEqual(health_proxy.status, 200, health_proxy.text())
        self.assertEqual(health_proxy.json()["data"]["status"], "ok")


if __name__ == "__main__":
    unittest.main(verbosity=2)
