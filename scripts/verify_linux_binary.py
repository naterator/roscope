"""Verify a statically linked ROScope Linux release binary and smoke core CLI commands."""

from __future__ import annotations

import argparse
import json
import os
import struct
import subprocess
import tempfile
from pathlib import Path


MACHINES = {"amd64": 62, "arm64": 183}
PT_DYNAMIC = 2
PT_INTERP = 3


def fail(message: str) -> None:
    raise SystemExit(message)


def check_elf(path: Path, arch: str) -> None:
    data = path.read_bytes()
    if data[:4] != b"\x7fELF":
        fail(f"{path} is not an ELF binary")
    header_size = 64
    if len(data) < header_size:
        fail(f"{path} has a truncated ELF64 header")
    if data[4] != 2:
        fail(f"{path} is not an ELF64 binary (class={data[4]})")
    if data[5] != 1:
        fail(f"{path} is not little-endian ELF (data encoding={data[5]})")
    if data[6] != 1:
        fail(f"{path} has an unsupported ELF version {data[6]}")
    endian = "<"
    machine = struct.unpack_from(endian + "H", data, 18)[0]
    version = struct.unpack_from(endian + "I", data, 20)[0]
    phoff = struct.unpack_from(endian + "Q", data, 32)[0]
    ehsize = struct.unpack_from(endian + "H", data, 52)[0]
    phentsize = struct.unpack_from(endian + "H", data, 54)[0]
    phnum = struct.unpack_from(endian + "H", data, 56)[0]
    if version != 1:
        fail(f"{path} has an unsupported ELF header version {version}")
    if ehsize != header_size:
        fail(f"{path} has an invalid ELF header size {ehsize}")
    if machine != MACHINES[arch]:
        fail(f"{path} is not an ELF {arch} binary (machine={machine})")
    if phoff < header_size or phnum == 0 or phentsize < 56:
        fail(f"{path} has an invalid ELF program-header table")
    table_end = phoff + phentsize * phnum
    if table_end < phoff or table_end > len(data):
        fail(f"{path} has truncated program headers")
    for index in range(phnum):
        entry = phoff + index * phentsize
        p_type = struct.unpack_from(endian + "I", data, entry)[0]
        if p_type == PT_DYNAMIC:
            fail(f"{path} has a dynamic ELF segment; Linux assets must not have DT_NEEDED dependencies")
        if p_type == PT_INTERP:
            fail(f"{path} has a dynamic ELF interpreter; build Linux assets with CGO_ENABLED=0")


def run(*args: str, env: dict[str, str]) -> bytes:
    result = subprocess.run(args, env=env, check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    return result.stdout


def smoke_cli(binary: Path) -> None:
    with tempfile.TemporaryDirectory(prefix="roscope-linux-smoke-") as directory:
        base = Path(directory)
        logs = base / "logs"
        logs.mkdir()
        config = base / "config.yaml"
        config.write_text(
            "\n".join(
                [
                    "version: 1",
                    f"log_dir: {logs.as_posix()}",
                    r"header: '^(?P<timestamp>\S+) source=(?P<source_ip>\S+) host=(?P<reported_host>\S+) tag=(?P<topics>\S+)\s+(?P<message>.*)$'",
                    "clock_skew: 5s",
                    "default_stream: general",
                    "streams: [{name: general}]",
                    "files: [{name: edge.log, site: lab, stream: general}]",
                    "routers: [{name: edge, hostname: edge.test, source_ip: 192.0.2.1, site: lab}]",
                    "levels: [{level: INFO}]",
                    "rules: [{id: keep, disposition: show}]",
                    "",
                ]
            ),
            encoding="utf-8",
        )
        (logs / "edge.log").write_text(
            "2026-12-20T12:00:00Z source=192.0.2.1 host=edge.test tag=system,info  online\n",
            encoding="utf-8",
        )
        env = os.environ.copy()
        env.update(
            {
                "HOME": str(base / "home"),
                "XDG_CONFIG_HOME": str(base / "config-home"),
                "ROSCOPE_CONFIG": str(config),
                "NO_COLOR": "1",
            }
        )
        (base / "home").mkdir()
        run(str(binary), "check-config", env=env)
        rows = json.loads(run(str(binary), "history", "--json", env=env))
        if len(rows) != 1:
            fail(f"expected 1 history row, got {len(rows)}")
        themes = run(str(binary), "config", "theme", "list", env=env).decode().splitlines()
        if len(themes) != 40:
            fail(f"expected 40 lines from config theme list, got {len(themes)}")


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("binary", type=Path)
    parser.add_argument("--arch", choices=sorted(MACHINES), required=True)
    args = parser.parse_args()
    args.binary = args.binary.resolve()
    if not args.binary.is_file() or not os.access(args.binary, os.X_OK):
        fail(f"binary is missing or not executable: {args.binary}")
    check_elf(args.binary, args.arch)
    version = json.loads(run(str(args.binary), "version", "--json", env=os.environ.copy()))
    if version.get("version") is None:
        fail(f"version output has no version: {version!r}")
    smoke_cli(args.binary)
    print(f"verified static linux/{args.arch} binary and CLI smoke")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
