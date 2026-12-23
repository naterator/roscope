#!/usr/bin/env python3
r"""Record a real ROScope TUI & CLI walkthrough as an asciicast v2 file.

Runs roscope against loopback HTTPS mock RouterOS REST endpoints and a
disposable synthetic syslog file so all four tabs (1 Logs, 2 Graphs,
3 Sources, 4 Settings), live Braille telemetry charts, theme previews,
YAML-highlighted Effective Configuration, and the floating Command Palette
are recorded with real binary output and zero private network data.

Usage:
    python3 scripts/record_demo.py ./bin/roscope assets/demo.cast
    agg --renderer resvg --theme github-dark --font-size 16 --line-height 1.32 \
        --text-font-family "JetBrains Mono,Fira Code,SF Mono,Menlo,Consolas,DejaVu Sans Mono,Liberation Mono,Apple Symbols,DejaVu Sans" \
        --speed 1.15 --fps-cap 18 --last-frame-duration 2.2 \
        assets/demo.cast assets/demo.gif
"""

from __future__ import annotations

import argparse
import base64
import codecs
import fcntl
import json
import math
import os
import pty
import re
import select
import ssl
import struct
import subprocess
import tempfile
import termios
import threading
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROWS, COLUMNS = 32, 112


def generate_self_signed_cert(tmp: Path) -> tuple[Path, Path, str]:
    """Generate a temporary loopback TLS cert with SAN=127.0.0.1 and localhost."""
    cert_path = tmp / "demo-ca.pem"
    key_path = tmp / "demo-ca.key"
    cnf_path = tmp / "openssl.cnf"
    cnf_path.write_text(
        "[req]\n"
        "distinguished_name = dn\n"
        "x509_extensions = v3_ext\n"
        "prompt = no\n"
        "[dn]\n"
        "CN = 127.0.0.1\n"
        "[v3_ext]\n"
        "basicConstraints = critical, CA:TRUE\n"
        "keyUsage = critical, digitalSignature, keyEncipherment, keyCertSign\n"
        "extendedKeyUsage = serverAuth\n"
        "subjectAltName = IP:127.0.0.1, DNS:localhost\n",
        encoding="utf-8",
    )
    subprocess.run(
        [
            "openssl", "req", "-x509", "-newkey", "ec",
            "-pkeyopt", "ec_paramgen_curve:prime256v1",
            "-nodes", "-days", "2",
            "-keyout", str(key_path),
            "-out", str(cert_path),
            "-config", str(cnf_path),
        ],
        check=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    b64 = base64.b64encode(cert_path.read_bytes()).decode("ascii")
    return cert_path, key_path, b64


class MockRouterState:
    def __init__(self, name: str, board: str, base_rx_mbps: float, base_tx_mbps: float, base_cpu: int, temp_c: int):
        self.name = name
        self.board = board
        self.base_rx_mbps = base_rx_mbps
        self.base_tx_mbps = base_tx_mbps
        self.base_cpu = base_cpu
        self.temp_c = temp_c
        self.started = time.monotonic()
        self.rx_bytes_wan = 12_400_000_000
        self.tx_bytes_wan = 4_800_000_000
        self.rx_pkts_wan = 18_000_000
        self.tx_pkts_wan = 9_500_000
        self.rx_bytes_lan = 8_100_000_000
        self.tx_bytes_lan = 11_200_000_000
        self.last_t = self.started
        self.lock = threading.Lock()

    def advance(self) -> tuple[float, int]:
        now = time.monotonic()
        dt = max(0.05, now - self.last_t)
        self.last_t = now
        elapsed = now - self.started
        wave = 0.65 + 0.35 * math.sin(elapsed * 0.9) + 0.15 * math.cos(elapsed * 2.1)
        rx_bps = self.base_rx_mbps * 1_000_000 * wave
        tx_bps = self.base_tx_mbps * 1_000_000 * (0.7 + 0.3 * math.cos(elapsed * 0.7))
        self.rx_bytes_wan += int((rx_bps / 8.0) * dt)
        self.tx_bytes_wan += int((tx_bps / 8.0) * dt)
        self.rx_pkts_wan += int(max(50, (rx_bps / 8000.0) * dt))
        self.tx_pkts_wan += int(max(30, (tx_bps / 8000.0) * dt))
        self.rx_bytes_lan += int((tx_bps / 8.0) * dt)
        self.tx_bytes_lan += int((rx_bps / 8.0) * dt)
        cpu = max(4, min(92, int(self.base_cpu + 14 * math.sin(elapsed * 0.8))))
        return elapsed, cpu


def start_mock_router_rest(cert_path: Path, key_path: Path, state: MockRouterState, logs: list[dict[str, str]]) -> ThreadingHTTPServer:
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            pass

        def do_GET(self):
            with state.lock:
                elapsed, cpu = state.advance()
                if self.path.startswith("/rest/log"):
                    payload = logs
                elif self.path.startswith("/rest/system/resource"):
                    payload = {
                        "version": "7.18.2 (stable)",
                        "board-name": state.board,
                        "uptime": "14d6h22m11s",
                        "cpu-load": str(cpu),
                        "cpu-count": "4",
                        "total-memory": str(1024 * 1024 * 1024),
                        "free-memory": str(612 * 1024 * 1024),
                        "total-hdd-space": str(128 * 1024 * 1024),
                        "free-hdd-space": str(94 * 1024 * 1024),
                    }
                elif self.path.startswith("/rest/system/resource/cpu"):
                    payload = [
                        {"cpu": "cpu0", "load": str(min(95, cpu + 6))},
                        {"cpu": "cpu1", "load": str(max(2, cpu - 4))},
                        {"cpu": "cpu2", "load": str(min(95, cpu + 2))},
                        {"cpu": "cpu3", "load": str(max(2, cpu - 7))},
                    ]
                elif self.path.startswith("/rest/system/health"):
                    payload = [
                        {"name": "cpu-temperature", "value": str(state.temp_c), "type": "C"},
                        {"name": "voltage", "value": "24.1", "type": "V"},
                    ]
                elif self.path.startswith("/rest/interface"):
                    payload = [
                        {
                            "name": "ether1-wan",
                            "type": "ether",
                            "running": "true",
                            "rx-byte": str(state.rx_bytes_wan),
                            "tx-byte": str(state.tx_bytes_wan),
                            "rx-packet": str(state.rx_pkts_wan),
                            "tx-packet": str(state.tx_pkts_wan),
                            "rx-error": "0",
                            "tx-error": "0",
                            "rx-drop": "0",
                            "tx-drop": "0",
                        },
                        {
                            "name": "ether2-lan",
                            "type": "ether",
                            "running": "true",
                            "rx-byte": str(state.rx_bytes_lan),
                            "tx-byte": str(state.tx_bytes_lan),
                            "rx-packet": str(state.tx_pkts_wan),
                            "tx-packet": str(state.rx_pkts_wan),
                            "rx-error": "0",
                            "tx-error": "0",
                            "rx-drop": "0",
                            "tx-drop": "0",
                        },
                    ]
                elif self.path.startswith("/rest/ip/firewall/connection/tracking"):
                    payload = {
                        "total-entries": str(420 + int(35 * math.sin(elapsed))),
                        "max-entries": "16384",
                    }
                elif self.path.startswith("/rest/interface/wifi/registration-table"):
                    payload = [
                        {"interface": "wifi-5g", "mac-address": "02:00:5E:10:00:01", "signal": "-54"},
                        {"interface": "wifi-5g", "mac-address": "02:00:5E:10:00:02", "signal": "-61"},
                        {"interface": "wifi-2g", "mac-address": "02:00:5E:10:00:03", "signal": "-67"},
                    ]
                elif self.path.startswith("/rest/interface/wireguard/peers"):
                    payload = [
                        {
                            "interface": "wg0",
                            "name": "laptop-vpn",
                            "last-handshake": "18s",
                            "rx": str(state.rx_bytes_wan // 12),
                            "tx": str(state.tx_bytes_wan // 10),
                        },
                        {
                            "interface": "wg0",
                            "name": "site-b-link",
                            "last-handshake": "42s",
                            "rx": str(state.rx_bytes_wan // 8),
                            "tx": str(state.tx_bytes_wan // 6),
                        },
                    ]
                else:
                    self.send_response(404)
                    self.end_headers()
                    return

            raw = json.dumps(payload).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(certfile=str(cert_path), keyfile=str(key_path))
    srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv


class Recording:
    def __init__(self, binary: Path, base: Path, cfg_path: Path):
        self.events: list[list] = []
        self.output = bytearray()
        self.decoder = codecs.getincrementaldecoder("utf-8")("replace")
        self.started = time.monotonic()
        self.timestamp = int(time.time())
        self.master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLUMNS, 0, 0))

        (base / "bin").mkdir(exist_ok=True)
        (base / "bin" / "roscope").symlink_to(binary)
        home = base / "home"
        home.mkdir(exist_ok=True)

        env = {key: os.environ[key] for key in ("LANG", "LC_ALL", "TMPDIR") if key in os.environ}
        env.update({
            "HOME": str(home),
            "XDG_CONFIG_HOME": str(base / "xdg"),
            "ROSCOPE_CONFIG": str(cfg_path),
            "ROSCOPE_COLOR": "always",
            "DEMO_CRED": "monitor:demo-secret",
            "TERM": "xterm-256color",
            "COLORTERM": "truecolor",
            "PATH": str(base / "bin") + os.pathsep + os.environ.get("PATH", os.defpath),
            "HISTFILE": os.devnull,
            "BASH_SILENCE_DEPRECATION_WARNING": "1",
            "PS1": "\\[\\e[38;2;142;230;245m\\]❯ \\[\\e[0m\\]",
        })

        def controlling_terminal():
            os.setsid()
            fcntl.ioctl(0, termios.TIOCSCTTY, 0)

        self.proc = subprocess.Popen(
            ["/bin/bash", "--noprofile", "--norc", "-i"],
            cwd=base,
            env=env,
            stdin=slave,
            stdout=slave,
            stderr=slave,
            preexec_fn=controlling_terminal,
        )
        os.close(slave)

    def read(self, seconds: float = 0.04) -> None:
        if select.select([self.master], [], [], seconds)[0]:
            try:
                chunk = os.read(self.master, 65536)
            except OSError:
                return
            if chunk:
                self.output.extend(chunk)
                text = self.decoder.decode(chunk)
                if text:
                    self.events.append([round(time.monotonic() - self.started, 4), "o", text])

    def hold(self, seconds: float) -> None:
        until = time.monotonic() + seconds
        while time.monotonic() < until:
            self.read(min(0.04, max(0.0, until - time.monotonic())))

    def send(self, data: bytes) -> None:
        self.events.append([round(time.monotonic() - self.started, 4), "i", data.decode("utf-8", "replace")])
        os.write(self.master, data)

    def wait(self, marker: str, start: int = 0, timeout: float = 10.0) -> None:
        until = time.monotonic() + timeout
        while time.monotonic() < until:
            self.read()
            text = re.sub(rb"\x1b\[[0-?]*[ -/]*[@-~]", b"", bytes(self.output[start:]))
            if marker.encode() in text:
                self.hold(0.18)
                return
        raise RuntimeError(f"Missing {marker!r} in output tail: {self.output[-1200:]!r}")

    def key(self, key: bytes, expected: str | None = None, hold_after: float = 0.25) -> None:
        start = len(self.output)
        self.send(key)
        if expected:
            self.wait(expected, start)
        if hold_after > 0:
            self.hold(hold_after)

    def mark(self, label: str) -> None:
        self.events.append([round(time.monotonic() - self.started, 4), "m", label])

    def type(self, text: str, delay: float = 0.045) -> None:
        for ch in text:
            self.send(("\r" if ch == "\n" else ch).encode())
            self.hold(delay)

    def command(self, text: str, pause: float = 1.2) -> None:
        self.type(text, 0.04)
        self.key(b"\r", "❯ ", hold_after=pause)

    def close(self) -> None:
        if self.proc.poll() is None:
            self.proc.kill()
            self.proc.wait(timeout=5)
        os.close(self.master)

    def save(self, path: Path, version: str) -> None:
        header = {
            "version": 2,
            "width": COLUMNS,
            "height": ROWS,
            "timestamp": self.timestamp,
            "title": f"ROScope {version} walkthrough",
            "env": {"TERM": "xterm-256color", "SHELL": "/bin/bash"},
        }
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("\n".join(json.dumps(row, ensure_ascii=False) for row in [header, *self.events]) + "\n", encoding="utf-8")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    binary = args.binary.resolve(strict=True)
    version = json.loads(subprocess.check_output([binary, "version", "--json"]))["version"]

    with tempfile.TemporaryDirectory(prefix="roscope-demo-", dir="/tmp") as tmp_str:
        base = Path(tmp_str)
        cert_path, key_path, ca_b64 = generate_self_signed_cert(base)
        now = datetime.now(timezone.utc)
        fmt_api = lambda sec_ago: (now - timedelta(seconds=sec_ago)).strftime("%Y-%m-%d %H:%M:%S")
        fmt_iso = lambda sec_ago: (now - timedelta(seconds=sec_ago)).strftime("%Y-%m-%dT%H:%M:%S.250Z")

        logs_a = [
            {".id": "*1", "time": fmt_api(180), "topics": "bridge,warning", "message": "ether2-lan: packet containing an RA message received on an untrusted port from node [MAC: 02:00:5E:10:24:69] - the packet has been dropped"},
            {".id": "*2", "time": fmt_api(140), "topics": "wireguard,info", "message": "wg0: [laptop-vpn] 551v1234567890abcdef1234567890abcdef1234LSQ=: handshake complete"},
            {".id": "*3", "time": fmt_api(95), "topics": "system,error,critical", "message": "login failure for user admin from 203.0.113.42 via ssh"},
            {".id": "*4", "time": fmt_api(45), "topics": "ospf,info", "message": "Neighbor 192.0.2.2 on vlan10-transit transitioned to Full"},
        ]
        logs_b = [
            {".id": "*10", "time": fmt_api(165), "topics": "wireless,info", "message": "02:00:5E:10:00:02@wifi-5g(lab-net) connected, signal strength -61"},
            {".id": "*11", "time": fmt_api(110), "topics": "firewall,warning", "message": "possible SYN flooding on tcp port 443 from 198.51.100.77 — rate limited"},
            {".id": "*12", "time": fmt_api(60), "topics": "dhcp,info", "message": "dhcp-lan assigned 192.0.2.104 for 02:00:5E:10:00:04 work-laptop"},
            {".id": "*13", "time": fmt_api(25), "topics": "interface,info", "message": "sfp-sfpplus1 link up (speed 10G, full duplex)"},
        ]

        srv_a = start_mock_router_rest(cert_path, key_path, MockRouterState("edge-a", "RB5009UG+S+", 285.0, 64.0, 26, 44), logs_a)
        srv_b = start_mock_router_rest(cert_path, key_path, MockRouterState("edge-b", "hAP ax3", 118.0, 38.0, 19, 49), logs_b)

        log_dir = base / "logs"
        log_dir.mkdir()
        (log_dir / "lab.log").write_text(
            f"{fmt_iso(180)} source=192.0.2.1 host=edge-a.lab.test tag=bridge,warning  ether2-lan: packet containing an RA message received on an untrusted port from node [MAC: 02:00:5E:10:24:69] - the packet has been dropped\n"
            f"{fmt_iso(120)} source=192.0.2.3 host=core-1.lab.test tag=bgp,warning  peer 198.51.100.1 (isp-transit) hold timer expired, resetting session\n"
            f"{fmt_iso(70)} source=192.0.2.3 host=core-1.lab.test tag=bgp,info  peer 198.51.100.1 (isp-transit) established, received 142 prefixes\n",
            encoding="utf-8",
        )

        cfg_path = base / "config.yaml"
        cfg_path.write_text(
            "# ROScope lab policy (synthetic RFC 5737 demo)\n"
            "version: 1\n"
            "theme: default-dark\n"
            "metrics_interval: 1s\n"
            f"log_dir: {log_dir.as_posix()}\n"
            "clock_skew: 5s\n"
            r"header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'" + "\n"
            "default_stream: general\n"
            "streams:\n"
            "  - name: general\n"
            "    report_field: general_lines\n"
            "routers:\n"
            "  - {name: edge-a, site: lab, hostname: edge-a.lab.test, source_ip: 192.0.2.1}\n"
            "  - {name: edge-b, site: lab, hostname: edge-b.lab.test, source_ip: 192.0.2.2}\n"
            "  - {name: core-1, site: lab, hostname: core-1.lab.test, source_ip: 192.0.2.3}\n"
            "inputs:\n"
            "  - name: edge-a-rest\n"
            "    type: routeros-rest\n"
            "    router: edge-a\n"
            "    site: lab\n"
            "    stream: general\n"
            f"    address: https://127.0.0.1:{srv_a.server_address[1]}\n"
            f"    tls_cert_b64: {ca_b64}\n"
            "    credentials_ref: env:DEMO_CRED\n"
            "    recent_entries: 100\n"
            "  - name: edge-b-rest\n"
            "    type: routeros-rest\n"
            "    router: edge-b\n"
            "    site: lab\n"
            "    stream: general\n"
            f"    address: https://127.0.0.1:{srv_b.server_address[1]}\n"
            f"    tls_cert_b64: {ca_b64}\n"
            "    credentials_ref: env:DEMO_CRED\n"
            "    recent_entries: 100\n"
            "  - name: lab-syslog\n"
            "    type: file\n"
            "    site: lab\n"
            "    stream: general\n"
            "    path: lab.log\n"
            "    format: auto\n"
            "skip_topics: [info, warning, error, critical, debug]\n"
            "levels:\n"
            "  - {level: CRIT, when: {topics: [critical]}}\n"
            "  - {level: ERROR, when: {topics: [error]}}\n"
            "  - {level: WARN, when: {topics: [warning]}}\n"
            "  - {level: INFO}\n"
            "severity_filters:\n"
            "  - {name: crit, levels: [CRIT]}\n"
            "  - {name: warn, levels: [CRIT, ERROR, WARN]}\n"
            "rules:\n"
            "  - {id: critical-auth, when: {topics: [critical]}, disposition: show, level: CRIT, reason: Critical security event}\n"
            "  - {id: warnings, when: {topics: [warning]}, disposition: show, level: WARN, reason: Router warning}\n"
            "  - {id: default-show, disposition: show, reason: Shown by default}\n",
            encoding="utf-8",
        )

        session = Recording(binary, base, cfg_path)
        try:
            session.wait("❯ ")
            session.mark("Launch ROScope TUI")
            session.type("roscope tui --since 15m")
            session.key(b"\r", "LIVE", hold_after=2.0)

            # 1 Logs: wrap long messages, toggle preview panel, inspect details.
            session.mark("Wrap long log lines")
            session.key(b"w", "(wrapped)", hold_after=1.4)
            session.key(b"w", hold_after=0.5)
            session.mark("Hide right detail panel and pan horizontally")
            session.key(b"d", hold_after=0.9)
            session.key(b"\x1b[C", hold_after=0.35)
            session.key(b"\x1b[C", hold_after=0.7)
            session.key(b"0", hold_after=0.35)
            session.key(b"d", hold_after=0.6)

            # 2 Graphs: live multi-router overview + single-router drilldown.
            session.mark("Live multi-color RouterOS telemetry graphs")
            session.key(b"2", "Fleet", hold_after=2.4)
            session.mark("Drill down into single router telemetry")
            session.key(b"\r", "Top Topics", hold_after=2.4)
            session.key(b"\x1b", hold_after=0.5)

            # 3 Sources: input & router health.
            session.mark("Inputs & router health")
            session.key(b"3", "Inputs & Router Health", hold_after=1.6)

            # 4 Settings: live theme picker preview + Effective Configuration YAML.
            session.mark("Interactive Settings & live theme preview")
            session.key(b"4", "Appearance", hold_after=0.9)
            session.key(b"\r", "Type to filter", hold_after=0.8)
            session.key(b"\x1b[B", hold_after=0.55)
            session.key(b"\x1b[B", hold_after=0.55)
            session.key(b"\x1b[B", hold_after=0.55)
            session.key(b"\x1b[B", hold_after=0.8)
            session.key(b"\x1b", hold_after=0.5)  # revert cleanly

            # Floating Command Palette -> :setup -> Esc, then Effective Config.
            session.mark("Floating Command Palette")
            session.key(b"\x10", "Command Palette", hold_after=0.8)
            session.type("effective", 0.055)
            session.hold(0.6)
            session.key(b"\x1b", hold_after=0.35)

            # Open Effective Configuration YAML modal from Settings.
            session.mark("Syntax-highlighted Effective Configuration")
            for _ in range(5):
                session.key(b"\x1b[B", hold_after=0.12)
            session.key(b"\r", "Effective Configuration", hold_after=1.3)
            session.key(b"\x1b[B", hold_after=0.25)
            session.key(b"\x1b[B", hold_after=0.25)
            session.key(b"\x1b[B", hold_after=0.7)
            session.key(b"\x1b", hold_after=0.4)

            # Return to Logs and quit cleanly.
            session.key(b"1", hold_after=0.8)
            session.key(b"q", "❯ ", hold_after=0.5)

            # Quick CLI summary at the end.
            session.mark("CLI stats and config")
            session.command("roscope stats --since 15m", pause=1.8)

            session.save(args.output, version)
            print(f"Recorded {session.events[-1][0]:.1f}s of real terminal output to {args.output}")
        finally:
            session.close()
            srv_a.shutdown()
            srv_b.shutdown()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
