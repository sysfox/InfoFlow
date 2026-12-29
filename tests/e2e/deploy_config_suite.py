#!/usr/bin/env python3
"""Static deployment, configuration, and supply-chain guard suite for InfoFlow.

Uses Python standard library only (zero external dependencies).
Run via:
    python -m unittest discover -s tests/e2e -p "deploy_config_suite.py" -v
"""

from __future__ import annotations

import hashlib
import json
import re
import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[2]


def _extract_compose_service_blocks(text: str) -> dict[str, str]:
    """Parse top-level `services:` blocks from a Docker Compose YAML file using stdlib only."""
    lines = text.splitlines()
    in_services = False
    services: dict[str, list[str]] = {}
    current_name: str | None = None

    for line in lines:
        stripped = line.strip()
        if not in_services:
            if line.startswith("services:"):
                in_services = True
            continue

        # Leaving `services:` when a new unindented top-level YAML key starts.
        if line and not line[0].isspace() and not stripped.startswith("#"):
            break

        service_match = re.match(r"^  ([a-zA-Z0-9_-]+):\s*$", line)
        if service_match:
            current_name = service_match.group(1)
            services[current_name] = []
            continue

        if current_name is not None:
            services[current_name].append(line)

    return {name: "\n".join(body) for name, body in services.items()}


def _extract_ports_from_block(block: str) -> list[str]:
    """Extract port mapping strings under `ports:` from a single Compose service block."""
    ports: list[str] = []
    in_ports = False
    for line in block.splitlines():
        if re.match(r"^    ports:\s*$", line):
            in_ports = True
            continue
        if in_ports:
            if re.match(r"^    [a-zA-Z0-9_-]+:", line):
                break
            m = re.match(r'^\s*-\s*["\']?([^"\'#\s]+)["\']?', line)
            if m:
                ports.append(m.group(1))
    return ports


def _extract_function_body(script: str, func_name: str) -> str:
    """Extract a POSIX/Bash function body (`func_name() { ... }`) from a shell script."""
    pattern = re.compile(
        rf"^{re.escape(func_name)}\s*\(\)\s*\{{(?P<body>.*?)^\}}",
        re.MULTILINE | re.DOTALL,
    )
    match = pattern.search(script)
    if not match:
        raise AssertionError(f"Function {func_name}() not found in script")
    return match.group("body")


def _parse_csp(csp_value: str) -> dict[str, list[str]]:
    """Parse a Content-Security-Policy header into directive -> token list."""
    directives: dict[str, list[str]] = {}
    for raw in csp_value.split(";"):
        part = raw.strip()
        if not part:
            continue
        tokens = part.split()
        directives[tokens[0].lower()] = tokens[1:]
    return directives


class DeployConfigGuardTests(unittest.TestCase):
    """Static security & configuration invariants for deploy, installer, Vercel, and repo hygiene."""

    def test_install_agent_scripts_byte_identical_and_lf_only(self) -> None:
        script_a = REPO_ROOT / "scripts" / "install-agent.sh"
        script_b = REPO_ROOT / "backend" / "internal" / "modules" / "node" / "install_agent.sh"

        self.assertTrue(script_a.is_file(), f"Missing {script_a}")
        self.assertTrue(script_b.is_file(), f"Missing {script_b}")

        bytes_a = script_a.read_bytes()
        bytes_b = script_b.read_bytes()

        self.assertGreater(len(bytes_a), 0, "scripts/install-agent.sh must not be empty")
        self.assertNotIn(b"\r", bytes_a, "scripts/install-agent.sh must use LF line endings (0 CR bytes)")
        self.assertNotIn(b"\r", bytes_b, "embedded install_agent.sh must use LF line endings (0 CR bytes)")
        self.assertTrue(bytes_a.startswith(b"#!/usr/bin/env bash\n"), "installer must begin with bash shebang")

        sha_a = hashlib.sha256(bytes_a).hexdigest()
        sha_b = hashlib.sha256(bytes_b).hexdigest()
        self.assertEqual(
            bytes_a,
            bytes_b,
            f"scripts/install-agent.sh ({sha_a[:12]}) and embedded install_agent.sh ({sha_b[:12]}) diverged",
        )

    def test_install_agent_security_invariants(self) -> None:
        script_path = REPO_ROOT / "scripts" / "install-agent.sh"
        text = script_path.read_text(encoding="utf-8")

        # 1. Auth code passed via INFOFLOW_AUTH_CODE env var (never leaked via ps argv on enroll).
        self.assertIn('AUTH_CODE="${INFOFLOW_AUTH_CODE:-}"', text)
        self.assertRegex(
            text,
            r'INFOFLOW_AUTH_CODE="\$AUTH_CODE"\s+"\$INSTALL_BIN"',
            "Installer must pass auth code to infoflow-agent via INFOFLOW_AUTH_CODE env var",
        )
        self.assertNotRegex(
            text,
            r'ENROLL_ARGS=\([^)]*--auth-code',
            "ENROLL_ARGS must not pass --auth-code on the agent command line",
        )

        # 2. Config path validation & no destructive `rm -rf` on custom config paths during uninstall.
        self.assertIn("validate_config_path", text)
        uninstall_body = _extract_function_body(text, "do_uninstall")
        self.assertNotRegex(
            uninstall_body,
            r"\brm\s+-[a-zA-Z]*r",
            "do_uninstall must never run recursive rm (`rm -r` / `rm -rf`) on config paths",
        )
        self.assertIn('rm -f "$CONFIG_PATH"', uninstall_body)
        self.assertIn('rmdir "$CONFIG_DIR"', uninstall_body)
        for protected_dir in ("/", "/etc", "/tmp", "/var", "/usr"):
            self.assertIn(protected_dir, uninstall_body, f"do_uninstall must guard system dir {protected_dir}")

        # 3. Mandatory fail-closed SHA-256 checksum verification + protocol & origin restriction.
        dl_body = _extract_function_body(text, "download_binary")
        self.assertIn("compute_sha256", dl_body)
        self.assertIn("--proto", dl_body)
        self.assertIn("--proto-redir", dl_body)
        self.assertIn("Refusing to download binary from untrusted URL", dl_body)
        self.assertIn("Refusing to install unverified binary", dl_body)
        self.assertIn("SHA-256 verification failed", dl_body)
        self.assertIn('actual_lc" != "$expected_lc', dl_body)

        # 4. Restrictive permissions on config dir & token-bearing config file.
        self.assertIn('chmod 0700 "$CONFIG_DIR"', text)
        self.assertIn('chmod 0600 "$CONFIG_PATH"', text)

    def test_deploy_entrypoint_lf_and_posix_hygiene(self) -> None:
        ep_path = REPO_ROOT / "deploy" / "entrypoint.sh"
        self.assertTrue(ep_path.is_file(), f"Missing {ep_path}")

        raw = ep_path.read_bytes()
        self.assertNotIn(b"\r", raw, "deploy/entrypoint.sh must have 0 CR bytes")

        text = raw.decode("utf-8")
        lines = text.splitlines()
        self.assertGreater(len(lines), 0)
        self.assertEqual(lines[0], "#!/bin/sh", "deploy/entrypoint.sh must declare POSIX #!/bin/sh")
        self.assertIn("set -eu", text)
        self.assertNotIn("[[", text, "POSIX /bin/sh entrypoint must not use bash [[ ... ]] syntax")
        self.assertNotIn("set -o pipefail", text, "POSIX /bin/sh entrypoint must not use bash pipefail")
        self.assertIn("chown -h infoflow:infoflow", text, "entrypoint must avoid following symlinks on chown")
        self.assertIn('exec su-exec infoflow /app/infoflow "$@"', text)

    def test_deploy_docker_compose_db_redis_hardening(self) -> None:
        compose_path = REPO_ROOT / "deploy" / "docker-compose.yml"
        self.assertTrue(compose_path.is_file(), f"Missing {compose_path}")

        text = compose_path.read_text(encoding="utf-8")
        services = _extract_compose_service_blocks(text)

        for svc_name in ("postgres", "postgres-secondary", "redis"):
            self.assertIn(svc_name, services, f"Expected service '{svc_name}' in deploy/docker-compose.yml")
            ports = _extract_ports_from_block(services[svc_name])
            self.assertGreater(len(ports), 0, f"Service '{svc_name}' must declare explicit port bindings")
            for binding in ports:
                self.assertTrue(
                    binding.startswith("127.0.0.1:"),
                    f"Service '{svc_name}' port binding '{binding}' must be restricted to 127.0.0.1",
                )

        # Require non-empty passwords via Compose required-var syntax (`:?`).
        for pg_svc in ("postgres", "postgres-secondary"):
            self.assertRegex(
                services[pg_svc],
                r"POSTGRES_PASSWORD:\s*\$\{POSTGRES_PASSWORD:\?[^}]+\}",
                f"{pg_svc} must require POSTGRES_PASSWORD with `:?` syntax",
            )

        redis_block = services["redis"]
        self.assertRegex(
            redis_block,
            r"REDIS_PASSWORD:\s*\$\{REDIS_PASSWORD:\?[^}]+\}",
            "redis must require REDIS_PASSWORD with `:?` syntax",
        )
        self.assertIn("--requirepass", redis_block, "redis command must enforce --requirepass")
        self.assertIn("REDISCLI_AUTH=", redis_block, "redis healthcheck must authenticate via REDISCLI_AUTH")

        # Production app services must default INFOFLOW_COOKIE_SECURE to true.
        for app_svc in ("backend", "backend-ha", "app"):
            self.assertIn(app_svc, services)
            self.assertIn(
                'INFOFLOW_COOKIE_SECURE: "${INFOFLOW_COOKIE_SECURE:-true}"',
                services[app_svc],
                f"Service '{app_svc}' must default INFOFLOW_COOKIE_SECURE to true",
            )

    def test_decoupled_infra_and_app_compose_contracts(self) -> None:
        infra_path = REPO_ROOT / "deploy" / "docker-compose.infra.yml"
        app_path = REPO_ROOT / "deploy" / "docker-compose.app.yml"
        self.assertTrue(infra_path.is_file(), f"Missing {infra_path}")
        self.assertTrue(app_path.is_file(), f"Missing {app_path}")

        infra_text = infra_path.read_text(encoding="utf-8")
        infra_services = _extract_compose_service_blocks(infra_text)
        for svc_name in ("postgres", "postgres-secondary", "redis"):
            self.assertIn(svc_name, infra_services, f"Expected '{svc_name}' in deploy/docker-compose.infra.yml")
            ports = _extract_ports_from_block(infra_services[svc_name])
            self.assertGreater(len(ports), 0, f"Service '{svc_name}' must declare explicit port bindings")
            for binding in ports:
                self.assertTrue(
                    binding.startswith("127.0.0.1:"),
                    f"Infra service '{svc_name}' port binding '{binding}' must be restricted to 127.0.0.1",
                )
        for pg_svc in ("postgres", "postgres-secondary"):
            self.assertRegex(
                infra_services[pg_svc],
                r"POSTGRES_PASSWORD:\s*\$\{POSTGRES_PASSWORD:\?[^}]+\}",
                f"{pg_svc} must require POSTGRES_PASSWORD with `:?` syntax",
            )
        redis_block = infra_services["redis"]
        self.assertRegex(
            redis_block,
            r"REDIS_PASSWORD:\s*\$\{REDIS_PASSWORD:\?[^}]+\}",
            "infra redis must require REDIS_PASSWORD with `:?` syntax",
        )
        self.assertIn("--requirepass", redis_block)
        self.assertIn("--appendonly yes", redis_block)
        self.assertIn("REDISCLI_AUTH=", redis_block)
        self.assertIn("infoflow_infra", infra_text)

        app_text = app_path.read_text(encoding="utf-8")
        app_services = _extract_compose_service_blocks(app_text)
        for forbidden in ("postgres", "postgres-secondary", "redis"):
            self.assertNotIn(
                forbidden,
                app_services,
                f"App-only compose must not declare stateful service '{forbidden}'",
            )
        for app_svc in ("backend", "backend-ha", "app", "frontend", "frontend-ha"):
            self.assertIn(app_svc, app_services, f"Expected '{app_svc}' in deploy/docker-compose.app.yml")
        for api_svc in ("backend", "backend-ha", "app"):
            self.assertIn(
                'INFOFLOW_COOKIE_SECURE: "${INFOFLOW_COOKIE_SECURE:-true}"',
                app_services[api_svc],
                f"App service '{api_svc}' must default INFOFLOW_COOKIE_SECURE to true",
            )
        self.assertIn("infoflow_infra", app_text)
        self.assertIn("external: true", app_text)

    def test_isolated_test_docker_compose_contract(self) -> None:
        compose_path = REPO_ROOT / "tests" / "docker-compose.test.yml"
        self.assertTrue(compose_path.is_file(), f"Missing {compose_path}")

        text = compose_path.read_text(encoding="utf-8")
        self.assertIn("name: infoflow-test", text)
        services = _extract_compose_service_blocks(text)

        for svc_name in ("postgres-test", "redis-test", "backend-test", "frontend-test"):
            self.assertIn(svc_name, services, f"Missing service '{svc_name}' in tests/docker-compose.test.yml")
            ports = _extract_ports_from_block(services[svc_name])
            self.assertGreater(len(ports), 0, f"{svc_name} must expose a loopback port")
            for binding in ports:
                self.assertTrue(
                    binding.startswith("127.0.0.1:"),
                    f"{svc_name} port binding '{binding}' must bind strictly to 127.0.0.1",
                )

        self.assertIn("/var/lib/postgresql/data", services["postgres-test"])
        self.assertIn("tmpfs:", services["postgres-test"])
        self.assertIn("15432", services["postgres-test"])
        self.assertIn("16379", services["redis-test"])
        self.assertIn("infoflow_test_redis_pw", services["redis-test"])
        self.assertIn("18080", services["backend-test"])
        self.assertIn("- backend", services["backend-test"], "backend-test must set network alias 'backend' for nginx")
        self.assertIn("INFOFLOW_RATE_LIMIT_PER_MIN", services["backend-test"])
        self.assertIn("13000", services["frontend-test"])

    def test_vercel_csp_and_theme_init_invariants(self) -> None:
        theme_init = REPO_ROOT / "frontend" / "public" / "theme-init.js"
        self.assertTrue(theme_init.is_file(), "frontend/public/theme-init.js must exist")
        self.assertGreater(theme_init.stat().st_size, 0, "frontend/public/theme-init.js must not be empty")

        index_html = (REPO_ROOT / "frontend" / "index.html").read_text(encoding="utf-8")
        self.assertIn('<script src="/theme-init.js"></script>', index_html)

        # Ensure zero inline scripts exist in frontend/index.html.
        script_tags = re.findall(r"<script(?P<attrs>[^>]*)>(?P<body>.*?)</script>", index_html, re.IGNORECASE | re.DOTALL)
        self.assertGreaterEqual(len(script_tags), 2, "Expected /theme-init.js and /src/main.tsx script tags")
        for attrs, body in script_tags:
            self.assertRegex(
                attrs,
                r'\bsrc="[^"]+"',
                f"Inline <script> tag without src attribute found in frontend/index.html: <script{attrs}>",
            )
            self.assertEqual(
                body.strip(),
                "",
                f"Script tag with src must not contain inline JS body: {body!r}",
            )

        for rel_path in ("vercel.json", "frontend/vercel.json"):
            cfg_path = REPO_ROOT / rel_path
            self.assertTrue(cfg_path.is_file(), f"Missing {rel_path}")
            data = json.loads(cfg_path.read_text(encoding="utf-8"))

            headers_rules = data.get("headers", [])
            global_rule = next((h for h in headers_rules if h.get("source") == "/(.*)"), None)
            self.assertIsNotNone(global_rule, f"{rel_path} must define headers for '/(.*)'")
            hdr_map = {item["key"]: item["value"] for item in global_rule.get("headers", [])}

            self.assertEqual(hdr_map.get("X-Content-Type-Options"), "nosniff", rel_path)
            self.assertEqual(hdr_map.get("X-Frame-Options"), "DENY", rel_path)
            self.assertEqual(hdr_map.get("Referrer-Policy"), "strict-origin-when-cross-origin", rel_path)

            csp_raw = hdr_map.get("Content-Security-Policy", "")
            self.assertTrue(csp_raw, f"{rel_path} must define Content-Security-Policy")
            csp = _parse_csp(csp_raw)
            script_src = csp.get("script-src") or []
            self.assertEqual(
                script_src,
                ["'self'", "'wasm-unsafe-eval'"],
                f"{rel_path} must strictly enforce `script-src 'self' 'wasm-unsafe-eval'` (got {script_src})",
            )
            self.assertNotIn("'unsafe-inline'", script_src, rel_path)
            self.assertNotIn("'unsafe-eval'", script_src, rel_path)
            self.assertEqual(csp.get("object-src"), ["'none'"], f"{rel_path} must enforce object-src 'none'")
            self.assertEqual(csp.get("frame-ancestors"), ["'none'"], f"{rel_path} must enforce frame-ancestors 'none'")
            self.assertEqual(csp.get("base-uri"), ["'self'"], f"{rel_path} must enforce base-uri 'self'")

            # Verify SPA rewrite excludes /theme-init.js so it is served as JS, never HTML.
            rewrites = data.get("rewrites", [])
            self.assertGreater(len(rewrites), 0, f"{rel_path} must define SPA fallback rewrite")
            spa_rewrite = next((rw for rw in rewrites if rw.get("destination") == "/index.html"), None)
            self.assertIsNotNone(spa_rewrite, f"{rel_path} must have an /index.html SPA rewrite")
            source_pattern = spa_rewrite["source"]
            self.assertIn("theme-init", source_pattern, f"{rel_path} rewrite must exclude theme-init.js")

            compiled = re.compile(f"^{source_pattern}$")
            self.assertIsNone(
                compiled.match("/theme-init.js"),
                f"{rel_path} rewrite pattern {source_pattern!r} must NOT match /theme-init.js",
            )
            self.assertIsNone(
                compiled.match("/api/v1/system/status"),
                f"{rel_path} rewrite pattern {source_pattern!r} must NOT match /api/v1/...",
            )
            self.assertIsNotNone(
                compiled.match("/workspaces/demo/issues"),
                f"{rel_path} rewrite pattern {source_pattern!r} must match SPA client routes",
            )

    def test_gitignore_covers_rust_worktrees_and_test_outputs(self) -> None:
        gitignore_path = REPO_ROOT / ".gitignore"
        self.assertTrue(gitignore_path.is_file(), "Missing .gitignore")

        entries = {
            line.strip()
            for line in gitignore_path.read_text(encoding="utf-8").splitlines()
            if line.strip() and not line.strip().startswith("#")
        }

        required_entries = [
            "/agent/target/",
            "/agent/Cargo.lock",
            ".worktrees/",
            "coverage/",
            "/frontend/coverage/",
            "coverage.out",
            "/tests/reports/",
            "/tests/.artifacts/",
            "test-results/",
        ]
        for entry in required_entries:
            self.assertIn(entry, entries, f".gitignore must ignore '{entry}'")

    def test_test_shell_scripts_use_lf_line_endings(self) -> None:
        tests_dir = REPO_ROOT / "tests"
        for sh_file in sorted(tests_dir.rglob("*.sh")):
            raw = sh_file.read_bytes()
            self.assertNotIn(
                b"\r",
                raw,
                f"{sh_file.relative_to(REPO_ROOT)} must use LF line endings (0 CR bytes)",
            )


if __name__ == "__main__":
    unittest.main(verbosity=2)
