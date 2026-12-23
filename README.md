# <img src="assets/logo.svg" alt="roscope" width="408">

[![CI](https://github.com/naterator/roscope/actions/workflows/ci.yml/badge.svg)](https://github.com/naterator/roscope/actions/workflows/ci.yml) [![Latest release](https://img.shields.io/github/v/release/naterator/roscope?label=release&color=8ee6f5)](https://github.com/naterator/roscope/releases/latest)

`roscope` (ROScope — RouterOS Scope) is a Go CLI, interactive terminal viewer,
and importable library for MikroTik RouterOS logs and live router telemetry. It
merges local syslog or raw RouterOS log files with live RouterOS API-SSL and
HTTPS REST endpoints under one YAML policy.

- **Zero assumed network config.** Every stream, router, header format,
  redaction, severity level, pairing rule, grouping window, and toggle lives in
  your YAML policy.
- **Modular multi-router inputs with cross-source deduplication.** Combine
  concurrent live RouterOS API-SSL (`:8729`) or HTTPS REST endpoints with local
  or rotated log files (`syslog`, `raw`, or `auto` framing). Identical entries
  arriving from both a log file and a live router are deduplicated automatically
  without collapsing repeated occurrences from a single source.
- **Four-tab TUI with live Braille telemetry.** Switch between `1 Logs`,
  `2 Graphs`, `3 Sources`, and `4 Settings`, open the floating `Ctrl+P` Command
  Palette over a dimmed scrim, preview all 39 themes live, or edit routers and
  test live connections right from the re-entrant Configuration Wizard with
  zero-restart hot-reload.
- **Scriptable CLI & verified self-updates.** Machine-clean JSON, JSONL, and TSV
  exports honor `NO_COLOR`, and `roscope update` verifies SHA-256 checksums and
  GitHub immutable-release attestations before replacing the binary atomically.

![ROScope terminal walkthrough showing multi-router logs, horizontal panning, live Braille telemetry graphs, theme previews, and syntax-highlighted YAML configuration](assets/demo.gif)

[Replayable terminal recording](assets/demo.cast) · [Recording script](scripts/record_demo.py)

## Install

This downloads the latest binary for macOS or Linux on amd64 or arm64.

```sh
curl -fLo roscope "https://github.com/naterator/roscope/releases/latest/download/roscope-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')"
chmod +x roscope
sudo mv roscope /usr/local/bin/
```

The regular release workflow builds prebuilt binaries for the core platforms
below. Choose `roscope-OS-ARCH` or the matching archive (`.gz`, `.xz`, or
`.zip`). On Windows, extract `roscope.exe` from the ZIP or rename the raw
`.exe` to `roscope.exe`. Every binary and archive ships with a `.sha256`
sidecar. [Downloads](https://github.com/naterator/roscope/releases/latest)

### Prebuilt release platforms

| OS | Architectures | Archives |
| --- | --- | --- |
| macOS | amd64, arm64 | `.gz` |
| Linux (static `CGO_ENABLED=0`) | amd64, arm64, ARMv7 | `.gz`, `.xz` |
| Windows | amd64, arm64 | `.zip` |

The Linux binaries are static (`CGO_ENABLED=0`). The release workflow tests
amd64 and arm64 on minimal Ubuntu 22.04 with trusted CA certificates installed.

### Additional supported platforms (source / opt-in builds)

ROScope also type-checks in CI and builds from source on the following
extended platforms (these are omitted from regular releases to keep release
builds fast, and can be included on demand via the `all_platforms` option in
the [Draft release assets](.github/workflows/release.yml) workflow or locally
with `bash scripts/build.sh --all-platforms`):

| OS | Architectures | Notes |
| --- | --- | --- |
| FreeBSD, NetBSD, OpenBSD | amd64, arm64 | Full CLI + TUI |
| DragonFly BSD, illumos, Solaris | amd64 | Full CLI + TUI |
| Plan 9 | amd64 | CLI-only (`roscope tui` unavailable) |

## Build from source

You’ll need Git and Go 1.27.5 or newer.

```sh
git clone https://github.com/naterator/roscope.git
cd roscope
make build
./bin/roscope version
sudo install -m 0755 bin/roscope /usr/local/bin/roscope
```

For a Linux release-compatible static build, run
`CGO_ENABLED=0 go build -trimpath -o roscope .`.

Command handlers live in `cmd/roscope/`. The CLI and TUI share log parsing,
classification, pairing, grouping, deduplication, modular inputs, TLS cert
import, and live telemetry collection in `pkg/roscope/`. App-specific code for
the terminal UI, themes, YAML settings editing, and release verification lives
in `internal/`.

### Go package support

Import `github.com/naterator/roscope/pkg/roscope` to load policies, stream or
query RouterOS logs, and poll live telemetry with zero Cobra or Bubble Tea
dependencies. Native CI tests the package on macOS, Linux (amd64 and arm64),
and Windows (amd64), and cross-checks all 17 release targets.

```go
package main

import (
	"context"
	"fmt"

	"github.com/naterator/roscope/pkg/roscope"
)

func run(ctx context.Context, path string) error {
	cfg, err := roscope.LoadConfig(path)
	if err != nil {
		return err
	}
	sess, err := roscope.Open(ctx, roscope.Options{Config: cfg})
	if err != nil {
		return err
	}
	defer sess.Close()

	res, err := sess.History(ctx, roscope.Filter{Router: "edge-a"})
	if err != nil {
		return err
	}
	for _, row := range res.Rows {
		fmt.Println(row.ID, row.Entry.RuleID, row.Summary)
	}
	return nil
}
```

## Set up

- **Config path precedence:** `--config FILE`, then `ROSCOPE_CONFIG`, then
  `${XDG_CONFIG_HOME:-$HOME/.config}/roscope/config.yaml`.
- Run `roscope setup` in an interactive terminal to launch the Bubble Tea v2
  Setup TUI (or pass `--cli` for line prompts, `--api` to jump directly into
  RouterOS API-SSL setup, or `--edit` to re-run the wizard on an existing
  config without losing comments, custom rules, or existing certs).
- If you launch `roscope` in an interactive terminal without a config file, it
  starts the first-run wizard automatically. Noninteractive runs without a
  config exit with code 2.
- UI preferences (`theme`, `color`, `tui.default`, `metrics_interval`) resolve
  independently of the network policy so `--help`, `version`, `update`,
  `config path`, `config edit`, and `config theme list` always work before a
  policy exists.

```sh
roscope setup            # interactive Setup TUI (API-SSL, files, or both)
roscope setup --api      # preselect direct RouterOS API-SSL setup
roscope setup --cli      # plain line prompts instead of the Setup TUI
roscope setup --edit     # re-run the wizard on an existing config file
roscope check-config     # validate YAML policy without reading logs
```

### Credentials and TLS trust

- **No plaintext secrets in YAML.** Every live RouterOS input references
  credentials through `credentials_ref`:
  - `keychain:<service>/<account>` — macOS Keychain (`security`) or Linux
    Secret Service (`secret-tool`)
  - `file:<path>` — private `0600` file (`username=...` / `password=...` or
    `user:pass`)
  - `env:<VAR_NAME>` — `user:pass` from the process environment
  Store or rotate credentials interactively with
  `roscope config set-credentials <input-name>` or inside the TUI Configuration
  Wizard. Credentials are never written to YAML and never expanded in
  `config render`, JSON exports, or error messages.
- **Per-connection certificate import.** Import a private CA certificate,
  intermediate chain, or router leaf certificate (PEM or DER; private keys are
  rejected) during setup, inside the TUI wizard, or with
  `roscope config import-cert <input-name> <cert-file>`. Certificates are
  normalized to PEM and stored inline as base64 `tls_cert_b64` so your config
  remains self-contained.

### Environment variables

| Variable | Effect |
| --- | --- |
| `XDG_CONFIG_HOME` | Base directory for the default config file (`$XDG_CONFIG_HOME/roscope/config.yaml`). Defaults to `~/.config`. |
| `ROSCOPE_CONFIG` | Selects the YAML config file. `--config` takes precedence. |
| `ROSCOPE_THEME` | Overrides the saved `theme` for one run. `--theme` takes precedence. |
| `ROSCOPE_COLOR` | Overrides the saved `color` policy (`auto`, `always`, `never`). `--color` and `--no-color` take precedence. |
| `ROSCOPE_METRICS_INTERVAL` | Overrides live telemetry poll cadence (`1s`, `2s`, `5s`, `10s`, `off`). |
| `NO_COLOR`, `TERM` | In `auto` mode, a nonempty `NO_COLOR` or `TERM=dumb` disables ANSI color. |
| `VISUAL`, `EDITOR` | External editor used by `roscope config edit` (`VISUAL` tried first). |

## Quick start

```sh
roscope setup --api
roscope check-config
roscope tui --since 30m
roscope history --since 1h --severity warn
roscope history --all --jsonl | jq '.entry.router'
roscope stats --since 24h --group-by router,rule
roscope replay-report --since 24h --json
```

## Commands

Run `roscope --help` for the full command list or `roscope help <command>` for
flags and aliases.

| Command | What it does |
| --- | --- |
| `tui` | Launch the interactive four-tab Bubble Tea v2 terminal viewer. |
| `watch` | Stream live filtered RouterOS logs to stdout (`--plain`, `--jsonl`, `--fields`). |
| `history` | Query historical logs across files and live RouterOS buffers (`--since`, `--until`, `--json`, `--jsonl`, `--fields`). |
| `show` | Print full metadata, matched rule, repeats, and nearby context for a snapshot row ID. |
| `stats` | Summarize visible, hidden, grouped, and per-dimension counts (`--group-by`, `--json`). |
| `replay-report` | Generate a complete policy replay report with rule counts, trackers, and diagnostics (`--json`). |
| `setup` | Run the interactive configuration wizard (`--tui`, `--cli`, `--api`, `--edit`). |
| `check-config` | Strictly parse and validate the YAML policy without opening log sources. |
| `config` | Inspect or modify saved YAML preferences, import TLS certs, or save credentials. |
| `update` | Check for, verify, and install signed GitHub releases (`--check`, `--dry-run`, `--json`, `--version`). |
| `version` | Print version metadata (`--json` includes version, commit, and build date). |
| `completion` | Generate shell completions for bash, zsh, fish, or powershell. |

All operational commands accept `--source file|api|all` and `--input NAME` to
target specific inputs, plus `--site`, `--router`, `--stream`, `--severity`,
`--topic`, `--peer`, `--search`, `--all`, `--raw-keys`, `--dir`, and
`--max-buffer`.

Machine-readable outputs (`--json`, `--jsonl`, `--fields`, `config path`,
`config * get`, `config render`, and shell completions) are always ANSI-free
even when `--color always` is passed. Invalid arguments or missing configs exit
with code 2; operational failures exit with code 1.

## Interactive TUI walkthrough

`roscope tui` uses four top-level tabs — **1 Logs**, **2 Graphs**, **3 Sources**,
and **4 Settings** — modeled after `qbitctl`’s canvas/scrim layout. Switch tabs
with `1`–`4`, `Tab` / `Shift+Tab`, or mouse clicks on the tab bar. Press `?`
for scrollable contextual help or `Ctrl+P` / `Ctrl+G p` / `:` to open the
floating **Command Palette** over a dimmed scrim.

Set `roscope config tui-default set true` (or toggle **TUI by default** in
`4 Settings`) to launch the TUI when running bare `roscope` in an interactive
terminal.

### `1 Logs` — Live & historical log inspection

- **Split preview & toggle (`d`).** On wide terminals (`>= 102` columns), the
  right-hand **Selected event** pane shows full router, level, topics, matched
  rule, reason, and wrapped message for the highlighted row. Press `d` to hide
  or restore the right pane and reclaim the full terminal width for the table.
- **Line wrapping (`w`) & horizontal panning (`←` / `→`).** Press `w` to wrap
  long log messages onto indented continuation lines aligned under the `Event`
  column so entire messages stay visible in the list (clicking any continuation
  line selects the owning event). When unwrapped, use `←` / `→` (or `h` / `l`)
  to pan the `Event` column horizontally while `Time UTC`, `Router`, `Level`,
  and `Topic` stay pinned on the left; press `0` to snap back to column 0.
- **Filtering, search, pause, and drilldown.**
  - `/` starts live incremental text search (`Enter` keeps, `Esc` clears,
    `Ctrl+C` leaves retaining the query).
  - `f` opens the filter editor (site, router, stream, severity, topic,
    WireGuard peer, raw key visibility, and custom YAML toggles).
  - `a` toggles between **Interesting** (policy-filtered & grouped) and **All**
    (expanded hidden & grouped rows) immediately on buffered records.
  - `Space` pauses/resumes live updates while buffering incoming backlog with
    an overflow counter.
  - `Enter` (or double-click) opens full **Event Details** with matched rule,
    grouped repeat samples, nearby same-router context, and `k` to toggle
    WireGuard public-key masking.
  - `r` reloads from all configured sources; `s` jumps to `3 Sources`.

### `2 Graphs` — Live multi-color RouterOS telemetry

- Polls configured `routeros-api` (persistent single-session API-SSL) and
  `routeros-rest` endpoints concurrently at the configured `metrics_interval`
  (default `2s`, configurable to `1s`, `2s`, `5s`, `10s`, or `off`).
- **Multi-router overview:** Per-router cards with CPU/RAM/flow sparklines,
  temperature/voltage badges, conntrack/Wi-Fi/WireGuard counts, plus Fleet
  Aggregate RX/TX and Fleet Log Activity Braille charts.
- **Single-router drilldown (`Enter` / `←` / `→`):** 2×2 dashboard with
  mirrored dual-series Braille RX/TX flow charts (cycle interfaces with `↑`/`↓`),
  CPU & per-core load bars, RAM/Disk/Temp/Voltage/Board/Uptime, Firewall
  Conntrack, Wi-Fi/CAPsMAN clients & RSSI, WireGuard active peers & tunnel
  rates (zero key material queried or stored), and per-router log velocity &
  top topics.
- **Controls:** `←`/`→` switch router, `p`/`P` focus next/previous panel,
  `f`/`z` fullscreen focused panel (`Esc` exits fullscreen), `↑`/`↓` select
  interface or scroll, `J`/`K` / `PgUp`/`PgDn` page-scroll overflow, `Enter`
  drill in/out, `t` cycles time window (`1m`, `5m`, `15m`), `m` cycles poll
  cadence (`1s`–`10s`), `Space` pauses/resumes polling, `r` forces an immediate
  poll.
- **File-only mode:** When only file inputs are configured (or `metrics_interval`
  is `off`), `2 Graphs` degrades cleanly to a live log velocity, severity,
  router volume, and top-topics dashboard.

### `3 Sources` — Input & router health

- Displays every configured file and live RouterOS input with color-coded
  connection state (`connected`, `ready`, `reconnecting`, `tls-error`,
  `auth-error`, `offline`), buffer time bounds, gap/dropped counts, full
  wrapped `LastError` diagnostics, and recent source diagnostics.

### `4 Settings` — Preferences, themes & re-entrant Configuration Wizard

- **Grouped preferences:** Change **Theme** (all 39 themes with color swatches
  and live preview behind the floating picker), **Color output**, **TUI by
  default**, and **Metrics poll interval**. `Enter` saves atomically while
  preserving YAML comments; `Ctrl+R` resets a preference to default; `Esc`
  reverts live previews with zero disk writes.
- **Effective Configuration modal:** Opens a wide (~86% terminal width),
  scrollable, syntax-highlighted YAML view of the resolved policy (credentials
  are never expanded).
- **Re-entrant Configuration Wizard (`Configuration wizard`, `Inputs`, `Log directory`, or `:setup`):**
  Pre-populates your existing routers, imported TLS certs (subject & SHA-256
  fingerprint), credential refs, file inputs, and `log_dir`. Add (`a` router /
  `f` file), edit (`Enter`), delete (`d` with confirmation), edit/clear
  `log_dir` (`l`), import/clear certs (`Ctrl+I` / `Ctrl+X`), or run an async
  **live Test Connection (`t` / `Ctrl+T`)** before saving. Confirming save
  persists any updated Keychain/`file:` credentials, patches the YAML via
  comment-preserving AST edits, and **hot-reloads the live TUI session**
  immediately with no restart.

## Modular inputs & cross-source deduplication

Mix live RouterOS endpoints and local/rotated files in one `inputs:` list:

```yaml
inputs:
  - name: edge-a-api
    type: routeros-api
    router: edge-a
    site: lab
    stream: general
    address: edge-a.example.net:8729
    tls_cert_b64: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t...
    server_name: edge-a.example.net
    credentials_ref: keychain:roscope/edge-a
    recent_entries: 1000
    fallback_rest: false

  - name: edge-b-rest
    type: routeros-rest
    router: edge-b
    site: lab
    stream: general
    address: https://edge-b.example.net
    tls_cert_b64: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t...
    credentials_ref: keychain:roscope/edge-b

  - name: lab-syslog
    type: file
    site: lab
    stream: general
    path: /var/log/routers/lab.log
    format: auto # auto | syslog | raw
```

When a router’s logs arrive through more than one source (for example, both a
central syslog file and a direct RouterOS API-SSL or REST connection), ROScope
deduplicates matching `(router, sorted topics, message)` records across
distinct inputs within a 2-second timestamp tolerance across both historical
snapshots and live streaming, while preserving 1-to-1 multiplicity for genuine
repeated events within the same source.

## Settings & themes

ROScope ships all **39 themes** (plus legacy aliases `catppuccin-mocha` →
`mocha` and `catppuccin-frappe` → `frappe`), with automatic terminal background
detection for `default`, `terminal-native` ANSI inheritance, and `NO_COLOR` /
`TERM=dumb` monochrome output.

```sh
roscope config path
roscope config theme list
roscope config theme set dracula
roscope config theme get
roscope config theme unset
roscope config color set auto           # auto | always | never
roscope config tui-default set true     # open TUI on bare `roscope` in a TTY
roscope config metrics-interval set 5s  # 1s | 2s | 5s | 10s | off
roscope config render                   # effective YAML (never expands secrets)
roscope config render --json
roscope config edit                     # validate in $VISUAL/$EDITOR before saving
roscope config import-cert edge-a-api ca.pem
roscope config set-credentials edge-a-api
```

`roscope config` commands accept unambiguous prefixes (`roscope co th l`,
`roscope co rend`) and print override warnings when CLI flags or environment
variables shadow a saved value.

## Updates

`roscope update --check` (or `--dry-run`) checks
[naterator/roscope releases](https://github.com/naterator/roscope/releases)
without modifying the binary. `roscope update` installs a newer release; a
development build requires `--version X.Y.Z` (or `vX.Y.Z`).

```sh
roscope version --json
roscope update --check --json
roscope update
roscope update --version 1.0.0
```

Before replacing the binary, ROScope verifies the downloaded asset’s SHA-256
checksum and verifies GitHub’s signed immutable-release attestation against the
repository, tag, and asset. For manual downloads, you can verify a release and
asset with GitHub CLI:

```sh
tag=1.0.0
asset=./roscope-darwin-arm64.gz
gh release verify "$tag" --repo naterator/roscope
gh release verify-asset "$tag" "$asset" --repo naterator/roscope
```

## Build and release checks

Run `make ci` for the native check suite (`fmt-check`, `vet`, `test -race`,
native + `40×12`/`80×24`/`120×40` PTY smoke, and release helper/asset checks),
`make check-coverage` to enforce the merged unit + smoke coverage floor
(`.coverage-floor`), and `bash scripts/check_cross_targets.sh` to type-check
all 17 release targets.
[CI workflow](.github/workflows/ci.yml) ·
[Coverage workflow](.github/workflows/coverage.yml) ·
[Native smoke harness](scripts/smoke_native.py)

Run `bash scripts/build.sh` to package the 7 core release targets and checksums
into `dist/`, or `bash scripts/build.sh --all-platforms` (or `ALL_PLATFORMS=true`)
to package all 17 supported platforms.

To cut a release, tag the exact commit that passed CI on `main` with a signed,
annotated version tag (for example `git tag -s 1.0.0 -m "Release 1.0.0"`). The
[draft release workflow](.github/workflows/release.yml) verifies the tag
signature and green CI, builds and tests the core Linux, macOS, and Windows
assets (or all 17 platforms when dispatched manually with `all_platforms`
enabled), and attaches them to a draft release. Enable release immutability and
publish the draft so GitHub signs the release attestations and runs
[published verification](.github/workflows/release-verify.yml).

## License

- Source is BSD 3-Clause licensed; see [LICENSE](LICENSE). Color palettes:
  [Catppuccin](https://catppuccin.com/palette/),
  [Nord](https://www.nordtheme.com/docs/colors-and-palettes/),
  [Gruvbox](https://github.com/morhetz/gruvbox), and
  [Solarized](https://ethanschoonover.com/solarized/).
