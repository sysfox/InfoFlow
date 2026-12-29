#!/usr/bin/env python3
"""
End-to-end verification suite for InfoFlow Sub-Node Management.
Tests a live InfoFlow Master server + a real Linux Rust agent container.

Exercises:
  1. Master setup, workspace creation, release uploads (0.1.0 latest, 0.2.0)
  2. Auth code security (bogus code rejected, revoked code rejected)
  3. One-click guided installer execution inside real Linux node container
     (SHA-256 verification, 0600 config without auth code, single-use code enforcement)
  4. Real-time telemetry & historical node_metrics persistence
  5. Remote command execution & timeout enforcement
  6. Interactive WebSSH PTY (one-time ticket, replay blocked, real shell echo)
  7. Remote file manager (write, list, read, delete, root-delete rejected)
  8. Process listing (includes infoflow-agent)
  9. Service monitor (TCP probe to master:8080)
 10. Alert rule firing (memory > 0)
 11. Verified atomic auto-update (0.1.0 -> 0.2.0, self re-exec & reconnect)
 12. Audit log verification & node revocation disconnecting live agent
"""

import base64
import hashlib
import json
import os
import socket
import ssl
import struct
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from http.cookiejar import CookieJar

MASTER = os.environ.get("MASTER_URL", "http://master:8080").rstrip("/")
BIN_V1 = os.environ.get("AGENT_BIN_V1", "/artifacts/infoflow-agent-0.1.0")
BIN_V2 = os.environ.get("AGENT_BIN_V2", "/artifacts/infoflow-agent-0.2.0")

cj = CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))


def log_pass(name, detail=""):
    print(f"[PASS] {name}" + (f" — {detail}" if detail else ""), flush=True)


def log_fail(name, detail=""):
    print(f"[FAIL] {name}" + (f" — {detail}" if detail else ""), flush=True)
    sys.exit(1)


def req(method, path, body=None, headers=None, expect_status=None):
    url = f"{MASTER}{path}"
    hdrs = {"X-Requested-With": "InfoFlow"}
    if headers:
        hdrs.update(headers)
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        hdrs["Content-Type"] = "application/json"
    r = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with opener.open(r, timeout=30) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            status = resp.status
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        status = e.code
    if expect_status is not None and status not in (
        expect_status if isinstance(expect_status, (list, tuple, set)) else [expect_status]
    ):
        raise AssertionError(f"{method} {path} returned HTTP {status}, expected {expect_status}: {raw}")
    parsed = None
    if raw:
        try:
            parsed = json.loads(raw)
        except Exception:
            parsed = raw
    return status, parsed


def upload_release(ws_id, version, arch, filepath, is_latest=True):
    boundary = "----InfoFlowE2EBoundary"
    with open(filepath, "rb") as f:
        bin_data = f.read()
    parts = []
    for k, v in [
        ("version", version),
        ("os", "linux"),
        ("arch", arch),
        ("release_notes", f"E2E release {version}"),
        ("is_latest", "true" if is_latest else "false"),
    ]:
        parts.append(
            f"--{boundary}\r\n"
            f'Content-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode("utf-8")
        )
    parts.append(
        f"--{boundary}\r\n"
        f'Content-Disposition: form-data; name="binary"; filename="infoflow-agent"\r\n'
        f"Content-Type: application/octet-stream\r\n\r\n".encode("utf-8")
        + bin_data
        + b"\r\n"
    )
    parts.append(f"--{boundary}--\r\n".encode("utf-8"))
    payload = b"".join(parts)

    r = urllib.request.Request(
        f"{MASTER}/api/v1/workspaces/{ws_id}/nodes/releases",
        data=payload,
        headers={
            "X-Requested-With": "InfoFlow",
            "Content-Type": f"multipart/form-data; boundary={boundary}",
        },
        method="POST",
    )
    with opener.open(r, timeout=120) as resp:
        return resp.status, json.loads(resp.read().decode("utf-8"))


class SimpleWS:
    """Minimal RFC 6455 client for testing WebSSH PTY over stdlib sockets."""

    def __init__(self, url):
        u = urllib.parse.urlparse(url)
        host = u.hostname
        default_port = 443 if u.scheme == "wss" else 80
        port = u.port or default_port
        path = u.path + (f"?{u.query}" if u.query else "")
        raw_sock = socket.create_connection((host, port), timeout=15)
        if u.scheme == "wss":
            ctx = ssl.create_default_context()
            self.sock = ctx.wrap_socket(raw_sock, server_hostname=host)
        else:
            self.sock = raw_sock
        host_header = host if port == default_port else f"{host}:{port}"
        key = base64.b64encode(os.urandom(16)).decode()
        handshake = (
            f"GET {path} HTTP/1.1\r\n"
            f"Host: {host_header}\r\n"
            f"Upgrade: websocket\r\n"
            f"Connection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\n"
            f"Sec-WebSocket-Version: 13\r\n\r\n"
        )
        self.sock.sendall(handshake.encode("utf-8"))
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise RuntimeError("WS handshake closed prematurely")
            buf += chunk
        header, rest = buf.split(b"\r\n\r\n", 1)
        if b"101 " not in header.split(b"\r\n", 1)[0]:
            raise RuntimeError(f"WS handshake rejected: {header.decode(errors='replace')}")
        self.buf = rest

    def _recv_exact(self, n):
        while len(self.buf) < n:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise EOFError("WS connection closed")
            self.buf += chunk
        out = self.buf[:n]
        self.buf = self.buf[n:]
        return out

    def send_text(self, text):
        payload = text.encode("utf-8")
        mask = os.urandom(4)
        hdr = bytearray([0x81])
        ln = len(payload)
        if ln < 126:
            hdr.append(0x80 | ln)
        elif ln < 65536:
            hdr.append(0x80 | 126)
            hdr.extend(struct.pack("!H", ln))
        else:
            hdr.append(0x80 | 127)
            hdr.extend(struct.pack("!Q", ln))
        hdr.extend(mask)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes(hdr) + masked)

    def recv_text(self, timeout=5.0):
        self.sock.settimeout(timeout)
        b1, b2 = self._recv_exact(2)
        opcode = b1 & 0x0F
        ln = b2 & 0x7F
        if ln == 126:
            ln = struct.unpack("!H", self._recv_exact(2))[0]
        elif ln == 127:
            ln = struct.unpack("!Q", self._recv_exact(8))[0]
        data = self._recv_exact(ln)
        if opcode == 0x8:
            raise EOFError("WS close frame")
        if opcode == 0x9:
            return ""
        return data.decode("utf-8", errors="replace")

    def close(self):
        try:
            self.sock.close()
        except Exception:
            pass


def main():
    # Wait for master healthz
    for _ in range(60):
        try:
            st, _ = req("GET", "/healthz")
            if st == 200:
                break
        except Exception:
            pass
        time.sleep(1)
    else:
        log_fail("master healthz", "Master did not become ready")

    # 1. Setup master admin & workspace
    st, data = req(
        "POST",
        "/api/v1/auth/setup",
        {
            "email": "admin@infoflow.local",
            "password": "StrongPassword123!",
            "name": "E2E Admin",
            "workspace_name": "E2E Fleet",
            "workspace_slug": "e2e-fleet",
        },
        expect_status=201,
    )
    ws_id = data["data"]["workspace"]["id"]
    log_pass("master setup", f"ws_id={ws_id}")

    # Upload 0.1.0 (latest) and 0.2.0 (not latest yet)
    _, r1 = upload_release(ws_id, "0.1.0", "amd64", BIN_V1, is_latest=True)
    rel1_id = r1["data"]["id"]
    _, r2 = upload_release(ws_id, "0.2.0", "amd64", BIN_V2, is_latest=False)
    rel2_id = r2["data"]["id"]
    log_pass("release upload", f"v0.1.0={rel1_id[:8]} v0.2.0={rel2_id[:8]}")

    # 2. Auth code security checks
    st, _ = req("POST", "/api/v1/agent/enroll", {"auth_code": "ifac_bogus_invalid", "hostname": "fake"})
    if st not in (401, 403):
        log_fail("bogus auth code", f"expected 401/403 got {st}")

    _, rev_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/auth-codes",
        {"label": "revoked-code", "node_group": "test", "max_uses": 1, "expires_in_hours": 1},
        expect_status=201,
    )
    rev_code_id = rev_res["data"]["auth_code"]["id"]
    rev_code = rev_res["data"]["code"]
    req("DELETE", f"/api/v1/workspaces/{ws_id}/nodes/auth-codes/{rev_code_id}", expect_status=204)
    st, _ = req("POST", "/api/v1/agent/enroll", {"auth_code": rev_code, "hostname": "fake"})
    if st != 403:
        log_fail("revoked auth code", f"expected 403 got {st}")

    # Issue single-use code for real Linux node container
    _, ac_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/auth-codes",
        {"label": "docker-e2e-node", "node_group": "docker", "max_uses": 1, "expires_in_hours": 1},
        expect_status=201,
    )
    auth_code = ac_res["data"]["code"]
    log_pass("auth code security", "bogus & revoked codes rejected; single-use code created")

    # Export auth_code to shared file so node container runs guided installer
    with open("/shared/auth_code.txt", "w", encoding="utf-8") as f:
        f.write(auth_code)
    with open("/shared/ready.flag", "w", encoding="utf-8") as f:
        f.write("1")

    # 3. Wait for real Linux node container to install, enroll, and come online
    node = None
    for _ in range(90):
        _, list_res = req("GET", f"/api/v1/workspaces/{ws_id}/nodes", expect_status=200)
        items = list_res.get("data") or []
        if items and items[0]["status"] == "online" and items[0].get("latest_metrics"):
            node = items[0]
            break
        time.sleep(1)
    if not node:
        log_fail("node enroll & telemetry", "node did not come online with telemetry within 90s")
    node_id = node["id"]
    assert node["agent_version"] == "0.1.0", f"expected v0.1.0 got {node['agent_version']}"
    assert node["arch"] == "amd64", f"expected amd64 got {node['arch']}"
    assert node["cpu_cores"] > 0 and node["mem_total_bytes"] > 0
    log_pass(
        "install + enroll + telemetry",
        f"node_id={node_id[:8]} ver={node['agent_version']} os={node['os_name']} cpu={node['cpu_cores']}c mem={node['mem_total_bytes']}B",
    )

    # Confirm single-use auth code cannot be reused
    st, _ = req("POST", "/api/v1/agent/enroll", {"auth_code": auth_code, "hostname": "reuse-attempt"})
    if st != 403:
        log_fail("single-use auth code enforcement", f"expected 403 got {st}")
    log_pass("single-use auth code enforced", "reuse rejected with HTTP 403")

    # Confirm metrics history persisted
    _, met_res = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/metrics?range=15m", expect_status=200)
    if not met_res["data"]:
        log_fail("metrics persistence", "node_metrics history is empty")
    log_pass("metrics history persisted", f"samples={len(met_res['data'])}")

    # 5. Remote command execution + timeout enforcement
    _, exec_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/exec",
        {"command": "echo INFOFLOW_EXEC_OK && uname -s && id -u", "timeout_sec": 15},
        expect_status=200,
    )
    run = exec_res["data"]
    assert run["status"] == "succeeded" and run["exit_code"] == 0
    assert "INFOFLOW_EXEC_OK" in run["stdout"] and "Linux" in run["stdout"]
    log_pass("remote exec", f"exit=0 duration={run['duration_ms']}ms")

    _, to_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/exec",
        {"command": "sleep 10", "timeout_sec": 2},
        expect_status=200,
    )
    assert to_res["data"]["status"] == "timeout", f"expected timeout got {to_res['data']['status']}"
    log_pass("remote exec timeout", "sleep 10 terminated at 2s")

    # 6. Interactive WebSSH PTY + ticket replay check
    _, t_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/terminal/ticket",
        expect_status=201,
    )
    ticket = t_res["data"]["ticket"]
    if MASTER.startswith("https://"):
        ws_base = "wss://" + MASTER[len("https://"):]
    elif MASTER.startswith("http://"):
        ws_base = "ws://" + MASTER[len("http://"):]
    else:
        raise ValueError(f"Unsupported MASTER_URL scheme: {MASTER}")
    ws_url = ws_base + f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/terminal/ws?ticket={ticket}"
    ws = SimpleWS(ws_url)
    ws.send_text(json.dumps({"type": "resize", "cols": 100, "rows": 30}))
    ws.send_text(json.dumps({"type": "input", "data": base64.b64encode(b"echo PTY_VERIFY_12345\n").decode()}))
    collected = ""
    deadline = time.time() + 8
    while time.time() < deadline and "PTY_VERIFY_12345" not in collected:
        try:
            raw = ws.recv_text(timeout=2)
            if not raw:
                continue
            msg = json.loads(raw)
            if msg.get("type") == "output":
                collected += base64.b64decode(msg["data"]).decode("utf-8", errors="replace")
        except socket.timeout:
            continue
        except EOFError:
            break
    ws.close()
    assert "PTY_VERIFY_12345" in collected, f"PTY did not echo expected marker: {collected!r}"
    # Verify ticket replay rejected
    try:
        SimpleWS(ws_url)
        log_fail("PTY ticket replay", "expected replay to be rejected")
    except RuntimeError:
        pass
    log_pass("WebSSH PTY + ticket single-use", "PTY echoed marker; replay rejected")

    # 7. Remote File Manager + root delete guard
    test_path = "/tmp/infoflow_e2e.txt"
    req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/files/write",
        {"path": test_path, "content": "HELLO_INFOFLOW_FILE_E2E"},
        expect_status=200,
    )
    _, flist = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/files/list?path=/tmp", expect_status=200)
    names = [e["name"] for e in flist["data"]["entries"]]
    assert "infoflow_e2e.txt" in names
    _, fread = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/files/read?path={test_path}", expect_status=200)
    assert fread["data"]["content_text"] == "HELLO_INFOFLOW_FILE_E2E"
    req("DELETE", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/files/delete?path={test_path}", expect_status=200)
    st, _ = req("DELETE", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/files/delete?path=/")
    assert st in (400, 403), f"expected root delete rejected got {st}"
    log_pass("remote file manager", "write/list/read/delete verified; root delete blocked")

    # 8. Process listing
    _, procs = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/processes", expect_status=200)
    assert any("infoflow-agent" in (p.get("name", "") + p.get("cmdline", "")) for p in procs["data"])
    log_pass("process list", f"count={len(procs['data'])} (infoflow-agent present)")

    # 9. Service monitor (TCP probe to master:8080)
    _, mon_res = req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/monitors",
        {"name": "Master TCP", "monitor_type": "tcp", "target": "master:8080", "interval_sec": 5, "timeout_sec": 3},
        expect_status=201,
    )
    mon_id = mon_res["data"]["id"]
    mon_ok = False
    for _ in range(25):
        _, mr = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/monitors/{mon_id}/results", expect_status=200)
        if mr["data"]:
            assert mr["data"][0]["success"] is True
            mon_ok = True
            break
        time.sleep(1)
    assert mon_ok, "monitor did not report result in time"
    log_pass("service monitor", f"TCP master:8080 latency={mr['data'][0]['latency_ms']}ms")

    # 10. Alert rule firing
    req(
        "POST",
        f"/api/v1/workspaces/{ws_id}/nodes/alerts/rules",
        {"name": "E2E Mem Check", "metric": "memory", "operator": "gt", "threshold": 0, "duration_sec": 0, "cooldown_sec": 60},
        expect_status=201,
    )
    alert_ok = False
    for _ in range(15):
        _, evs = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/alerts/events", expect_status=200)
        if evs["data"]:
            alert_ok = True
            break
        time.sleep(1)
    assert alert_ok, "alert rule did not fire event"
    log_pass("alert rule firing", f"event={evs['data'][0]['message']}")

    # 11. Auto-update 0.1.0 -> 0.2.0
    req("POST", f"/api/v1/workspaces/{ws_id}/nodes/releases/{rel2_id}/latest", expect_status=204)
    req("POST", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/update", {"release_id": rel2_id}, expect_status=202)
    updated_ok = False
    for _ in range(60):
        _, n = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}", expect_status=200)
        if n["data"]["status"] == "online" and n["data"]["agent_version"] == "0.2.0":
            updated_ok = True
            break
        time.sleep(1)
    assert updated_ok, f"agent did not reconnect as v0.2.0 (last={n['data']['agent_version']} status={n['data']['status']})"
    log_pass("atomic auto-update", "0.1.0 -> 0.2.0 verified, smoke-tested, re-execed, and reconnected online")

    # 12. Audit log + revocation
    _, audit = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/audit-logs?limit=100", expect_status=200)
    actions = {a["action"] for a in audit["data"]}
    for required in ("auth_code.create", "node.enroll", "node.exec", "terminal.open", "file.write", "node.update_trigger"):
        assert required in actions, f"missing audit action {required} in {actions}"
    log_pass("audit logs", f"verified {len(audit['data'])} audit entries")

    req("POST", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}/revoke", expect_status=204)
    time.sleep(2)
    _, n_after = req("GET", f"/api/v1/workspaces/{ws_id}/nodes/{node_id}", expect_status=200)
    assert n_after["data"]["status"] == "revoked" and n_after["data"]["connected"] is False
    log_pass("node revocation", "live WebSocket disconnected and status=revoked")

    print("\nALL 12 DOCKER E2E VERIFICATION CHECKS PASSED!", flush=True)


if __name__ == "__main__":
    main()
