package roscope_test

import (
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/naterator/roscope/pkg/roscope"
)

func TestExternalAPIConsumerWorkflow(t *testing.T) {
	ctx := context.Background()
	sess, err := roscope.Open(ctx, roscope.Options{Config: exampleConfig(t), LogDir: filepath.Join("..", "..", "testdata")})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sess.Close()

	res, err := sess.History(ctx, roscope.Filter{})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if res.TotalParsed == 0 {
		t.Fatalf("expected parsed entries")
	}

	// Verify key rules fired accurately.
	wantRules := []string{
		"hide-monitoring-session",
		"hide-paired-service-api",
		"show-unmatched-service-api",
		"flag-ambiguous-service-pair",
		"hide-mobile-wg-handshake",
		"hide-bravo-printer-reconnect",
		"toggle-dhcpv6-pd-debug",
		"group-ra-guard",
		"show-auth-failure",
		"show-serious",
		"show-roaming-serious",
		"flag-identity-mismatch",
		"flag-malformed",
		"show-monitoring-low-volume",
	}
	for _, r := range wantRules {
		if res.RuleCounts[r] == 0 {
			t.Errorf("expected rule %q to match at least one fixture line; counts=%v", r, res.RuleCounts)
		}
	}

	// Verify RA Guard grouping collapsed 3 edge1/ether2 rows into 1 DisplayRow with Count=3,
	// while edge1/wifi2 and edge2/ether2 remained separate visible rows.
	raRows := 0
	edge1Ether2Count := 0
	for _, row := range res.Rows {
		if row.Entry.RuleID == "group-ra-guard" {
			raRows++
			if row.Entry.Router == "edge1" && row.Entry.Interface == "ether2" {
				edge1Ether2Count = row.Count
			}
		}
	}
	if raRows != 3 {
		t.Errorf("expected 3 distinct RA Guard groups (edge1/ether2, edge1/wifi2, edge2/ether2), got %d", raRows)
	}
	if edge1Ether2Count != 3 {
		t.Errorf("expected edge1/ether2 RA Guard count=3, got %d", edge1Ether2Count)
	}

	// Verify WireGuard keys are masked in display summary and non-mobile peers remain visible.
	foundSiteWG := false
	for _, row := range res.Rows {
		if strings.Contains(row.Summary, "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC=") {
			t.Errorf("WireGuard public key leaked unmasked in summary: %s", row.Summary)
		}
		if row.Entry.WGPeer == "gw0" {
			foundSiteWG = true
		}
		if row.Entry.WGPeer == "laptop-a" || row.Entry.WGPeer == "laptop-c" {
			t.Errorf("expected mobile WG retry/give-up for %s to be hidden by default", row.Entry.WGPeer)
		}
	}
	if !foundSiteWG {
		t.Errorf("expected site WireGuard peer 'gw0' handshake warning to stay visible")
	}

	// Verify all three critical failed SSH logins remain visible.
	authUsers := map[string]bool{}
	for _, row := range res.Rows {
		if row.Entry.Action == "login_failure" {
			authUsers[row.Entry.Account+"@"+row.Entry.Router] = true
		}
	}
	for _, key := range []string{"backups@edge0", "vt100@gw0", "superadmin@gw0"} {
		if !authUsers[key] {
			t.Errorf("missing seeded critical login failure %s", key)
		}
	}

	// Verify mixed script,error,debug stays visible.
	foundScriptErr := false
	for _, row := range res.Rows {
		if row.Entry.ScriptName == "alpha-ipv6-ddns" && row.Entry.RuleID == "show-serious" {
			foundScriptErr = true
		}
	}
	if !foundScriptErr {
		t.Errorf("expected script,error,debug line to remain visible under show-serious")
	}

	// Verify office printer disconnect duration was tracked separately (6 seconds).
	if res.PrinterDisconnects.DisconnectCount != 1 || res.PrinterDisconnects.ReconnectCount != 1 {
		t.Errorf("unexpected printer stats: %+v", res.PrinterDisconnects)
	}
	if res.PrinterDisconnects.TotalOffline != 6*time.Second {
		t.Errorf("expected 6s printer offline duration, got %s", res.PrinterDisconnects.TotalOffline)
	}

	// Verify unusual printer disconnect reason stayed visible.
	foundUnusualPrinter := false
	for _, row := range res.Rows {
		if strings.Contains(row.Summary, "4-way handshake timeout") {
			foundUnusualPrinter = true
		}
	}
	if !foundUnusualPrinter {
		t.Errorf("expected non-routine printer disconnect reason to stay visible")
	}

	// Verify Get + Context lookup by opaque ID works and unknown ID returns typed ErrNotFound.
	firstID := res.Rows[0].ID
	got, err := sess.Get(ctx, firstID)
	if err != nil || got.ID != firstID {
		t.Fatalf("Get(%s) failed: %v", firstID, err)
	}
	cw, err := sess.Context(ctx, firstID, 2, 2)
	if err != nil || cw.Target.ID != firstID {
		t.Fatalf("Context(%s) failed: %v", firstID, err)
	}
	_, err = sess.Get(ctx, "r-999999")
	if !errors.Is(err, roscope.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Verify cancellation returns context.Canceled cleanly.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := sess.History(cctx, roscope.Filter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestDHCPv6DebugToggleAndLowVolumeMonitoring(t *testing.T) {
	ctx := context.Background()
	sess, err := roscope.Open(ctx, roscope.Options{Config: exampleConfig(t), LogDir: filepath.Join("..", "..", "testdata")})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sess.Close()

	withDHCP, err := sess.History(ctx, roscope.Filter{Toggles: map[string]bool{"include-dhcpv6-debug": true}})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if withDHCP.RuleCounts["show-dhcpv6-pd-debug"] != 2 {
		t.Errorf("expected 2 ALPHA-PD-DHCP debug lines shown when toggled, got %d", withDHCP.RuleCounts["show-dhcpv6-pd-debug"])
	}

	withLowVol, err := sess.History(ctx, roscope.Filter{Toggles: map[string]bool{"hide-low-volume-monitoring": true}})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if withLowVol.RuleCounts["show-monitoring-low-volume"] != 0 {
		t.Errorf("expected low-volume monitoring sessions hidden when opted in, got %d", withLowVol.RuleCounts["show-monitoring-low-volume"])
	}
}

func TestGzipRotationMergeAndChronologicalOrder(t *testing.T) {
	dir := t.TempDir()

	// Older gzipped rotation.
	gzPath := filepath.Join(dir, "alpha.log-20261218.gz")
	f, err := os.Create(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	_, _ = gz.Write([]byte("2026-12-18T10:00:00.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  older gzip event\n"))
	_ = gz.Close()
	_ = f.Close()

	// Uncompressed dated rotation.
	rotPath := filepath.Join(dir, "alpha.log-20261219")
	if err := os.WriteFile(rotPath, []byte("2026-12-19T10:00:00.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  middle dated event\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Active current file.
	curPath := filepath.Join(dir, "alpha.log")
	if err := os.WriteFile(curPath, []byte("2026-12-20T10:00:00.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  newest active event\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	sess, err := roscope.Open(ctx, roscope.Options{Config: exampleConfig(t), LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	res, err := sess.History(ctx, roscope.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 merged rows across gz + dated + active, got %d", len(res.Rows))
	}
	want := []string{"older gzip event", "middle dated event", "newest active event"}
	for i, w := range want {
		if res.Rows[i].Summary != w {
			t.Errorf("row %d: want %q, got %q", i, w, res.Rows[i].Summary)
		}
	}
}

func TestWatchRotationDrainAndTruncation(t *testing.T) {
	dir := t.TempDir()
	alphaLog := filepath.Join(dir, "alpha.log")
	if err := os.WriteFile(alphaLog, []byte("2026-12-20T01:00:00.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  initial\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := roscope.Open(ctx, roscope.Options{Config: exampleConfig(t),
		LogDir:       dir,
		PollInterval: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ch, err := sess.Watch(ctx, roscope.Filter{Site: "alpha"}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		for range ch {
		}
	}()

	// Give follower a moment to open initial inode.
	time.Sleep(80 * time.Millisecond)

	// Unix inode-swap rotation (rename while open) is not supported on Windows.
	if runtime.GOOS != "windows" {
		// Append late line to old inode, rename it away, and create a new inode.
		oldF, err := os.OpenFile(alphaLog, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		rotated := filepath.Join(dir, "alpha.log-20261220")
		if err := os.Rename(alphaLog, rotated); err != nil {
			_ = oldF.Close()
			t.Fatal(err)
		}
		// Late write to old inode after rename!
		_, _ = oldF.WriteString("2026-12-20T01:00:01.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  late old inode write\n")
		_ = oldF.Close()

		if err := os.WriteFile(alphaLog, []byte("2026-12-20T01:00:02.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  fresh new inode write\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		seen := map[string]bool{}
		seenRotationDiag := false
		deadline := time.After(3 * time.Second)
		for !(seen["late old inode write"] && seen["fresh new inode write"] && seenRotationDiag) {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("watch channel closed early; seen=%v diag=%v", seen, seenRotationDiag)
				}
				if ev.Row != nil {
					seen[ev.Row.Summary] = true
				}
				if ev.Diagnostic != nil && ev.Diagnostic.Kind == "rotation" {
					seenRotationDiag = true
				}
			case <-deadline:
				t.Fatalf("timed out waiting for rotation drain; seen=%v diag=%v", seen, seenRotationDiag)
			}
		}
	}

	// Now test truncation on the active file (works across Unix and Windows).
	if err := os.WriteFile(alphaLog, []byte("2026-12-20T01:00:03.000+00:00 source=192.0.2.10 host=edge0.alpha.example.net tag=system,warning  short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seenTrunc := false
	deadline := time.After(3 * time.Second)
	for !seenTrunc {
		select {
		case ev := <-ch:
			if ev.Diagnostic != nil && ev.Diagnostic.Kind == "truncation" {
				seenTrunc = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for truncation diagnostic")
		}
	}
}

func TestSanitizeTerminalControlsAndBidi(t *testing.T) {
	raw := "hello \x1b[31mred\x1b[0m \u202eevil\x07\tline\nnext"
	got := roscope.SanitizeDisplay(raw)
	if strings.Contains(got, "\x1b") || strings.Contains(got, "\u202e") || strings.Contains(got, "\n") || strings.Contains(got, "\t") {
		t.Fatalf("unsafe terminal control remained in sanitized output: %q", got)
	}
	if !strings.Contains(got, `\x07`) {
		t.Errorf("expected bell control neutralized as \\x07, got %q", got)
	}
}

func exampleConfig(t *testing.T) *roscope.Config {
	t.Helper()
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
