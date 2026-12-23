"""Native CLI and PTY smoke test for a built roscope binary."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def fail(message: str) -> None:
    raise SystemExit(message)


def run(binary: Path, *args: str, env: dict[str, str], expect_code: int = 0) -> subprocess.CompletedProcess[str]:
    result = subprocess.run(
        [str(binary), *args],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        timeout=30,
    )
    if result.returncode != expect_code:
        fail(
            f"{args!r} exited {result.returncode}, expected {expect_code}\n"
            f"stdout:\n{result.stdout}\nstderr:\n{result.stderr}"
        )
    return result


def smoke_pty(binary: Path, cfg_path: Path, log_dir: Path, base_env: dict[str, str]) -> None:
    if os.name != "posix":
        return
    try:
        import fcntl
        import pty
        import select
        import struct
        import termios
    except ImportError:
        return

    for width, height in ((40, 12), (80, 24), (120, 40)):
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", height, width, 0, 0))
        env = dict(base_env)
        env["TERM"] = "xterm-256color"
        env["NO_COLOR"] = "1"
        proc = subprocess.Popen(
            [str(binary), "tui", "--config", str(cfg_path), "--dir", str(log_dir), "--since", "2026-12-19"],
            stdin=slave,
            stdout=slave,
            stderr=slave,
            env=env,
            close_fds=True,
        )
        os.close(slave)

        def drain() -> None:
            while True:
                r, _, _ = select.select([master], [], [], 0.0)
                if not r:
                    break
                try:
                    if not os.read(master, 4096):
                        break
                except OSError:
                    break

        def read_until(needle: str, timeout: float = 4.0) -> str:
            buf = bytearray()
            end = time.time() + timeout
            while time.time() < end:
                r, _, _ = select.select([master], [], [], 0.1)
                if r:
                    try:
                        chunk = os.read(master, 4096)
                    except OSError:
                        break
                    if not chunk:
                        break
                    buf.extend(chunk)
                    if needle.encode() in buf:
                        return buf.decode("utf-8", "replace")
            return buf.decode("utf-8", "replace")

        def expect(keys: bytes, needle: str, label: str) -> None:
            drain()
            if keys:
                os.write(master, keys)
            out = read_until(needle)
            if needle not in out:
                proc.terminate()
                os.close(master)
                fail(f"PTY {width}x{height}: {label}: missing {needle!r} after {keys!r}: {out!r}")

        expect(b"", "LIVE", "initial frame")

        # Number shortcuts switch across all four tabs.
        expect(b"2", "File-only mode", "2 -> Graphs")
        expect(b"3", "Inputs & Router Health", "3 -> Sources")
        expect(b"4", "Appearance", "4 -> Settings")
        expect(b"1", "login failure", "1 -> Logs")

        # Tab and Shift+Tab cycle through the tabs and wrap around.
        expect(b"\t", "File-only mode", "Tab -> Graphs")
        expect(b"\t", "Inputs & Router Health", "Tab -> Sources")
        expect(b"\t", "Appearance", "Tab -> Settings")
        expect(b"\t", "login failure", "Tab -> Logs")
        expect(b"\x1b[Z", "Appearance", "Shift+Tab -> Settings")
        expect(b"\x1b[Z", "Inputs & Router Health", "Shift+Tab -> Sources")
        expect(b"\x1b[Z", "File-only mode", "Shift+Tab -> Graphs")
        expect(b"\x1b[Z", "login failure", "Shift+Tab -> Logs")

        # Open command palette with Ctrl+P, verify it opens, then close with Esc.
        expect(b"\x10", "Command Palette", "Ctrl+P palette")
        os.write(master, b"\x1b")
        drain()
        time.sleep(0.1)
        drain()

        # Open Settings with Ctrl+G c, verify it opens, cancel with Esc, then quit with q.
        expect(b"\x07c", "Appearance", "Ctrl+G c Settings")
        expect(b"\x1b", "login failure", "Esc from Settings -> Logs")
        os.write(master, b"q")

        deadline = time.time() + 4.0
        while proc.poll() is None and time.time() < deadline:
            r, _, _ = select.select([master], [], [], 0.1)
            if r:
                try:
                    os.read(master, 4096)
                except OSError:
                    break
        rc = proc.wait(timeout=3)
        os.close(master)
        if rc != 0:
            fail(f"PTY {width}x{height}: expected exit 0, got {rc}")


def main() -> int:
    if len(sys.argv) != 2:
        fail("usage: smoke_native.py <roscope-binary>")
    binary = Path(sys.argv[1]).resolve()
    if not binary.is_file():
        fail(f"binary not found: {binary}")

    with tempfile.TemporaryDirectory(prefix="roscope-smoke-") as tmp:
        base = Path(tmp)
        cfg_home = base / "xdg"
        log_dir = base / "logs"
        log_dir.mkdir()
        cfg_path = base / "config.yaml"
        cfg_path.write_text(
            "\n".join(
                [
                    "# Smoke config comment",
                    "version: 1",
                    f"log_dir: {log_dir.as_posix()}",
                    r"header: '^(?P<timestamp>\S+) source=(?P<source_ip>\S+) host=(?P<reported_host>\S+) tag=(?P<topics>\S+)\s+(?P<message>.*)$'",
                    "clock_skew: 5s",
                    "default_stream: general",
                    "streams:",
                    "  - name: general",
                    "    report_field: general_lines",
                    "files:",
                    "  - name: lab.log",
                    "    site: lab",
                    "    stream: general",
                    "routers:",
                    "  - name: edge",
                    "    hostname: edge.lab.test",
                    "    source_ip: 192.0.2.10",
                    "    site: lab",
                    "levels:",
                    "  - {level: CRIT, when: {topics: [critical]}}",
                    "  - {level: ERROR, when: {topics: [error]}}",
                    "  - {level: INFO}",
                    "severity_filters:",
                    "  - {name: critical, levels: [CRIT]}",
                    "rules:",
                    "  - {id: keep, disposition: show}",
                    "",
                ]
            ),
            encoding="utf-8",
        )
        (log_dir / "lab.log").write_text(
            "2026-12-20T12:00:00Z source=192.0.2.10 host=edge.lab.test tag=system,error,critical  login failure for user admin from 203.0.113.5 via ssh\n"
            "2026-12-20T12:00:05Z source=192.0.2.10 host=edge.lab.test tag=system,info  interface ether1 link up\n",
            encoding="utf-8",
        )

        env = os.environ.copy()
        env.update(
            {
                "HOME": str(base / "home"),
                "XDG_CONFIG_HOME": str(cfg_home),
                "ROSCOPE_CONFIG": str(cfg_path),
                "NO_COLOR": "1",
            }
        )
        (base / "home").mkdir()

        # 1. Version metadata check.
        ver_raw = run(binary, "version", "--json", env=env).stdout
        ver = json.loads(ver_raw)
        if not ver.get("version"):
            fail(f"version --json missing version: {ver_raw!r}")
        expected_tag = os.environ.get("RELEASE_TAG")
        expected_commit = os.environ.get("RELEASE_COMMIT")
        if expected_tag and ver["version"] != expected_tag:
            fail(f"version mismatch: got {ver['version']!r}, want {expected_tag!r}")
        if expected_commit and ver.get("commit") != expected_commit:
            fail(f"commit mismatch: got {ver.get('commit')!r}, want {expected_commit!r}")

        # 2. Help & config subcommands (including 39-theme catalog).
        help_out = run(binary, "--help", env=env).stdout
        if "Available Commands:" not in help_out:
            fail(f"unexpected --help output: {help_out!r}")

        path_out = run(binary, "config", "path", env=env).stdout.strip()
        if Path(path_out) != cfg_path:
            fail(f"config path mismatch: got {path_out!r}, want {str(cfg_path)!r}")

        themes_out = run(binary, "config", "theme", "list", env=env).stdout.splitlines()
        if len(themes_out) != 40:
            fail(f"expected 40 lines from config theme list (header + 39 themes), got {len(themes_out)}")

        run(binary, "config", "theme", "set", "dracula", env=env)
        if run(binary, "config", "theme", "get", env=env).stdout.strip() != "dracula":
            fail("config theme set/get round-trip failed")

        rendered = run(binary, "config", "render", env=env).stdout
        if "# Smoke config comment" not in rendered or "theme: dracula" not in rendered:
            fail(f"config render did not preserve comment/theme:\n{rendered}")

        rendered_json = json.loads(run(binary, "config", "render", "--json", env=env).stdout)
        if rendered_json.get("theme") != "dracula":
            fail(f"config render --json unexpected theme: {rendered_json!r}")

        # 3. Policy check, history, stats, and replay-report.
        run(binary, "check-config", env=env)
        rows = json.loads(run(binary, "history", "--json", env=env).stdout)
        if len(rows) != 2:
            fail(f"expected 2 history rows, got {len(rows)}")
        stats = json.loads(run(binary, "stats", "--json", env=env).stdout)
        if stats.get("TotalParsed", stats.get("total_parsed")) != 2:
            fail(f"unexpected stats JSON: {stats!r}")
        rep = json.loads(run(binary, "replay-report", "--json", env=env).stdout)
        if rep.get("TotalLines", rep.get("total_lines")) != 2:
            fail(f"unexpected replay-report JSON: {rep!r}")

        # 4. PTY matrix smoke on Unix.
        smoke_pty(binary, cfg_path, log_dir, env)

    print("native smoke tests passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
