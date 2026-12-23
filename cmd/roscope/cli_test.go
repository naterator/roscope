package roscopecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	roscopecmd "github.com/naterator/roscope/cmd/roscope"
	"github.com/naterator/roscope/pkg/roscope"
)

func testdataDir(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func runCLI(t *testing.T, args []string, tty bool) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
		In:       strings.NewReader(""),
		Out:      &out,
		Err:      &errBuf,
		Now:      func() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) },
		IsInTTY:  func() bool { return tty },
		IsOutTTY: func() bool { return tty },
		Env: func(k string) string {
			if k == "ROSCOPE_CONFIG" {
				return "../../config/example.yaml"
			}
			return ""
		},
	})
	return code, out.String(), errBuf.String()
}

func TestCLIBareHelpAndTUIRedirectedError(t *testing.T) {
	code, out, errOut := runCLI(t, nil, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("bare roscope exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "roscope") || !strings.Contains(out, "history") || !strings.Contains(out, "watch") {
		t.Fatalf("unexpected bare help output:\n%s", out)
	}

	// Explicit tui without TTY fails cleanly with ExitUsage on stderr.
	code, out, errOut = runCLI(t, []string{"tui", "--dir", testdataDir(t)}, false)
	if code != roscopecmd.ExitUsage {
		t.Fatalf("expected ExitUsage (2) for redirected tui, got %d (out=%q err=%q)", code, out, errOut)
	}
	if out != "" || !strings.Contains(errOut, "interactive terminal required") {
		t.Fatalf("unexpected redirected tui streams: out=%q err=%q", out, errOut)
	}
}

func TestCLIHistoryJSONFieldsAndShowRoundtrip(t *testing.T) {
	dir := testdataDir(t)

	// Output conflict validation fails before opening files.
	code, _, errOut := runCLI(t, []string{"history", "--dir", "/nonexistent", "--json", "--jsonl"}, false)
	if code != roscopecmd.ExitUsage || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("expected output conflict ExitUsage, got %d err=%q", code, errOut)
	}

	// --no-header without --fields fails.
	code, _, errOut = runCLI(t, []string{"history", "--dir", dir, "--no-header"}, false)
	if code != roscopecmd.ExitUsage {
		t.Fatalf("expected ExitUsage for --no-header alone, got %d err=%q", code, errOut)
	}

	// JSON history output parses cleanly without ANSI and feeds show <id>.
	code, out, errOut := runCLI(t, []string{"history", "--dir", dir, "--json"}, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("history --json failed: %d err=%s", code, errOut)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("ANSI escape leaked into JSON stdout")
	}
	var rows []roscope.DisplayRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out)
	}
	if len(rows) == 0 {
		t.Fatalf("expected non-empty rows")
	}

	// Feed emitted ID into roscope show.
	targetID := rows[0].ID
	code, showOut, showErr := runCLI(t, []string{"show", targetID, "--dir", dir, "--json"}, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("show %s failed: %d err=%s", targetID, code, showErr)
	}
	var cw roscope.ContextWindow
	if err := json.Unmarshal([]byte(showOut), &cw); err != nil {
		t.Fatalf("show --json invalid: %v", err)
	}
	if cw.Target.ID != targetID {
		t.Fatalf("show target ID=%q want %q", cw.Target.ID, targetID)
	}

	// TSV fields export.
	code, tsvOut, tsvErr := runCLI(t, []string{"history", "--dir", dir, "--fields", "id,router,rule_id", "--no-header"}, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("history --fields failed: %d err=%s", code, tsvErr)
	}
	lines := strings.Split(strings.TrimSpace(tsvOut), "\n")
	if len(lines) != len(rows) {
		t.Fatalf("TSV row count %d != JSON row count %d", len(lines), len(rows))
	}
	if len(strings.Split(lines[0], "\t")) != 3 {
		t.Fatalf("expected 3 tab-separated columns, got %q", lines[0])
	}
}

func TestCLIStatsAndReplayReport(t *testing.T) {
	dir := testdataDir(t)

	code, out, errOut := runCLI(t, []string{"stats", "--dir", dir, "--group", "router,rule", "--json"}, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("stats failed: %d err=%s", code, errOut)
	}
	var st roscope.StatsResult
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("stats JSON invalid: %v", err)
	}
	if st.TotalParsed == 0 || len(st.Rows) == 0 {
		t.Fatalf("expected non-empty stats: %+v", st)
	}

	code, repOut, repErr := runCLI(t, []string{"replay-report", "--dir", dir, "--json"}, false)
	if code != roscopecmd.ExitOK {
		t.Fatalf("replay-report failed: %d err=%s", code, repErr)
	}
	var rep roscope.ReplayReport
	if err := json.Unmarshal([]byte(repOut), &rep); err != nil {
		t.Fatalf("replay-report JSON invalid: %v", err)
	}
	if rep.CriticalCount != 3 {
		t.Errorf("expected 3 critical login failures in fixture replay report, got %d", rep.CriticalCount)
	}
	if rep.FlaggedCount < 3 {
		t.Errorf("expected at least 3 flagged rows (mismatch, malformed, ambiguous), got %d", rep.FlaggedCount)
	}
}

func TestPrivateFieldsAndCompleteReports(t *testing.T) {
	dir := t.TempDir()
	key := "+" + strings.Repeat("B", 42) + "="
	first := "2026-12-15T01:00:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=wireguard,info  wireguard1: [other] " + key + ": handshake\n"
	second := "2026-12-19T02:00:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  https://freedns.afraid.org/dynamic/update.php?TEST+TOKEN=\n"
	if err := os.WriteFile(filepath.Join(dir, "alpha-routine.log"), []byte(first+second), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, diag := runCLI(t, []string{"history", "--all", "--dir", dir, "--jsonl"}, false)
	if code != 0 || strings.Count(out, "\n") != 2 || strings.Contains(out, key) || strings.Contains(out, "TEST+TOKEN") {
		t.Fatalf("masked export: %v %s %s", code, out, diag)
	}
	for _, cmd := range []string{"stats", "replay-report"} {
		args := []string{cmd, "--dir", dir, "--max-buffer", "1", "--json"}
		if code, _, _ := runCLI(t, args, false); code == 0 {
			t.Errorf("%s returned partial totals", cmd)
		}
		code, out, diag := runCLI(t, append(args, "--until", "2026-12-16T00:00:00Z"), false)
		if code != 0 || !strings.Contains(out, "wireguard") {
			t.Errorf("dated %s: %d %s %s", cmd, code, out, diag)
		}
	}
}
