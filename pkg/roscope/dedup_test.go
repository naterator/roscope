package roscope_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/naterator/roscope/pkg/roscope"
)

func TestDeduplicateEntriesCrossSourceAndMultiplicity(t *testing.T) {
	base := time.Date(2026, 12, 22, 23, 58, 44, 0, time.UTC)

	makeEntry := func(input, router string, ts time.Time, topics []string, msg string) roscope.Entry {
		return roscope.Entry{
			InputName: input,
			Router:    router,
			Timestamp: ts,
			Topics:    topics,
			Message:   msg,
		}
	}

	entries := []roscope.Entry{
		// Same event from API-SSL (.000Z) and syslog file (.412Z) with reordered topics -> deduplicated to 1.
		makeEntry("edge1-api", "edge1", base, []string{"bridge", "warning"}, "ether2: RA packet dropped"),
		makeEntry("alpha-file", "edge1", base.Add(412*time.Millisecond), []string{"warning", "bridge"}, "ether2: RA packet dropped"),
		// Two genuine identical events in the same second from ONE source -> both kept,
		// and two matching duplicates from the second source -> both dropped (net 2).
		makeEntry("edge1-api", "edge1", base.Add(5*time.Second), []string{"system", "info"}, "user monitoring logged in"),
		makeEntry("edge1-api", "edge1", base.Add(5*time.Second), []string{"system", "info"}, "user monitoring logged in"),
		makeEntry("alpha-file", "edge1", base.Add(5*time.Second+200*time.Millisecond), []string{"system", "info"}, "user monitoring logged in"),
		makeEntry("alpha-file", "edge1", base.Add(5*time.Second+300*time.Millisecond), []string{"system", "info"}, "user monitoring logged in"),
		// Different router with identical message at same timestamp -> NOT deduplicated.
		makeEntry("edge2-api", "edge2", base, []string{"bridge", "warning"}, "ether2: RA packet dropped"),
		// Same router/message outside tolerance window (> 2s later) -> NOT deduplicated.
		makeEntry("alpha-file", "edge1", base.Add(10*time.Second), []string{"bridge", "warning"}, "ether2: RA packet dropped"),
	}

	got, dropped := roscope.DeduplicateEntries(entries, roscope.DefaultCrossSourceDedupWindow)
	if dropped != 3 {
		t.Fatalf("dropped=%d, want 3 (got %d entries)", dropped, len(got))
	}
	if len(got) != 5 {
		t.Fatalf("len(got)=%d, want 5: %+v", len(got), got)
	}
}

func TestMultiSourceSnapshotAndWatchDeduplicatesFileAndLiveAPI(t *testing.T) {
	pki := makeTestPKI(t, "edge-a.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-a.example.net"})
	caB64, _, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}

	srv := startMockRouterOSAPI(t, pki.tlsCert, "mon", "pwA", []map[string]string{
		{".id": "*1", "time": "2026-12-20 14:00:01", "topics": "bridge,warning", "message": "ether2: RA dropped"},
		{".id": "*2", "time": "2026-12-20 14:00:05", "topics": "system,warning", "message": "api-only event"},
	})

	dir := t.TempDir()
	logFile := filepath.Join(dir, "lab.log")
	initialLog := "2026-12-20T14:00:01.350Z source=192.0.2.1 host=edge-a.example.net tag=bridge,warning  ether2: RA dropped\n" +
		"2026-12-20T14:00:03.000Z source=192.0.2.1 host=edge-a.example.net tag=system,warning  file-only event\n"
	if err := os.WriteFile(logFile, []byte(initialLog), 0o600); err != nil {
		t.Fatal(err)
	}

	policy := fmt.Sprintf(`
version: 1
log_dir: %q
clock_skew: 5s
header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'
default_stream: general
streams: [{name: general}]
routers:
  - {name: edge-a, site: lab, source_ip: 192.0.2.1, hostname: edge-a.example.net}
inputs:
  - name: edge-a-live
    type: routeros-api
    router: edge-a
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-a.example.net
    credentials_ref: env:CRED_A
    recent_entries: 50
  - name: lab-syslog
    type: file
    site: lab
    stream: general
    path: lab.log
    format: auto
skip_topics: [info, warning, error, critical, debug]
levels:
  - {level: WARN, when: {topics: [warning]}}
  - {level: INFO}
rules:
  - {id: keep, disposition: show}
`, dir, srv.ln.Addr().String(), caB64)

	cfg, err := roscope.ParseConfig([]byte(policy))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := roscope.Open(ctx, roscope.Options{
		Config:       cfg,
		PollInterval: 30 * time.Millisecond,
		Now:          func() time.Time { return time.Date(2026, 12, 20, 14, 1, 0, 0, time.UTC) },
		ResolveCredential: func(_ context.Context, _ string) (roscope.Credential, error) {
			return roscope.Credential{Username: "mon", Password: "pwA"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Snapshot should merge 4 raw records (2 API + 2 file) into 3 deduplicated rows.
	res, err := sess.History(ctx, roscope.Filter{})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 deduplicated rows, got %d: %+v", len(res.Rows), res.Rows)
	}

	// Live Watch: deliver the exact same event via BOTH API-SSL and file tailing,
	// plus a trailing sentinel event; only 1 copy of the duplicated event should emerge.
	watchCtx, watchCancel := context.WithTimeout(ctx, 4*time.Second)
	defer watchCancel()
	ch, err := sess.Watch(watchCtx, roscope.Filter{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		watchCancel()
		for range ch {
		}
	}()

	time.Sleep(60 * time.Millisecond)
	srv.liveCh <- map[string]string{".id": "*3", "time": "2026-12-20 14:00:20", "topics": "bridge,warning", "message": "live duplicate event"}
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("2026-12-20T14:00:20.400Z source=192.0.2.1 host=edge-a.example.net tag=bridge,warning  live duplicate event\n")
	_, _ = f.WriteString("2026-12-20T14:00:25.000Z source=192.0.2.1 host=edge-a.example.net tag=system,warning  watch sentinel\n")
	_ = f.Close()

	dupCount := 0
	sawSentinel := false
	for !sawSentinel {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("watch channel closed before sentinel")
			}
			if ev.Row == nil {
				continue
			}
			if ev.Row.Entry.Message == "live duplicate event" {
				dupCount++
			}
			if ev.Row.Entry.Message == "watch sentinel" {
				sawSentinel = true
			}
		case <-watchCtx.Done():
			t.Fatalf("timed out waiting for watch sentinel (dupCount=%d)", dupCount)
		}
	}
	if dupCount != 1 {
		t.Fatalf("expected live duplicate event to appear exactly once across API+file, got %d", dupCount)
	}
}
