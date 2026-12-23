//go:build !plan9

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/naterator/roscope/pkg/roscope"
)

func TestRefreshKeepsSubscriptionAndFollowsTail(t *testing.T) {
	session := fixtureSession(t)
	cfg := session.Config()
	m := NewModel(context.Background(), Options{Live: true, Session: session})
	defer m.cancel()
	m.gen = 2
	e := cfg.ParseLine("2026-12-20T01:00:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  failed", roscope.SourceLocation{File: "alpha.log"})
	e.ID = "before"
	m.SeedEntries([]roscope.Entry{e})
	e.ID = "after"
	_, cmd := m.Update(watchBatchMsg{gen: 1, event: roscope.WatchEvent{Entry: &e}, open: true})
	if cmd == nil || len(m.rows) != 2 || m.selectedID != "after" {
		t.Fatalf("watch lost after refresh: %d rows selected %q", len(m.rows), m.selectedID)
	}
}

func TestHistoryDoesNotLoseOrDuplicateConcurrentRows(t *testing.T) {
	session := fixtureSession(t)
	cfg := session.Config()
	m := NewModel(context.Background(), Options{Live: true, Session: session})
	defer m.cancel()
	var entries []roscope.Entry
	for _, value := range []string{"before", "during", "after"} {
		e := cfg.ParseLine("2026-12-20T01:00:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  "+value, roscope.SourceLocation{File: "alpha.log"})
		e.ID = value
		entries = append(entries, e)
	}
	for _, e := range entries[1:] {
		m.Update(watchBatchMsg{event: roscope.WatchEvent{Entry: &e}, open: true})
	}
	m.Update(historyLoadedMsg{entries: entries[:2]})
	if len(m.rows) != 3 || m.rows[2].ID != "after" {
		t.Fatalf("snapshot lost live events or duplicated rows: %v", m.rows)
	}
}

func TestLiveTelemetryAndLogFlowIntegration(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		Live:       true,
		NoColor:    true,
	})
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	if m.graphs.store != s.MetricsStore() {
		t.Fatal("NewModel did not wire graphs.store to Session.MetricsStore()")
	}
	if m.graphs.liveInputsPresent {
		t.Fatal("synthetic file-only config unexpectedly reports live telemetry inputs")
	}
	if m.graphs.pollInterval != roscope.DefaultMetricsInterval {
		t.Errorf("pollInterval = %v, want config default %v", m.graphs.pollInterval, roscope.DefaultMetricsInterval)
	}

	now := time.Now().UTC()
	parse := func(ts time.Time, msg string, line int) roscope.Entry {
		t.Helper()
		lineText := ts.Format(time.RFC3339Nano) + " 198.51.100.1 rtr-west.example sys " + msg
		return s.Config().ParseLine(lineText, roscope.SourceLocation{File: "edge.txt", LineNumber: line})
	}
	e1 := parse(now.Add(-20*time.Second), "first", 1)
	e2 := parse(now.Add(-10*time.Second), "second", 2)
	m.SeedEntries([]roscope.Entry{e1, e2})

	flowTotal := func() int {
		series := m.graphs.logFlow.Series("", 5*time.Minute, now)
		total := 0
		for _, n := range series.RouterTotal {
			total += n
		}
		return total
	}
	if got := flowTotal(); got != 2 {
		t.Fatalf("SeedEntries did not seed logFlow: total=%d, want 2", got)
	}

	// Live watch batches feed logFlow.Add on every entry.
	live := parse(now, "live entry", 3)
	live.ID = "live-1"
	m.Update(watchBatchMsg{gen: m.gen, event: roscope.WatchEvent{Entry: &live}, open: true})
	if got := flowTotal(); got != 3 {
		t.Fatalf("watchBatchMsg did not update logFlow: total=%d, want 3", got)
	}

	// History reloads seed logFlow from the full snapshot.
	m.Update(historyLoadedMsg{gen: m.gen, entries: []roscope.Entry{e1, e2, live}})
	if got := flowTotal(); got != 3 {
		t.Fatalf("historyLoadedMsg did not reseed logFlow: total=%d, want 3", got)
	}

	// Tab shortcut "2" enters modeGraphs.
	m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	if m.ModeName() != "graphs" {
		t.Fatalf("key 2 mode = %s, want graphs", m.ModeName())
	}
	if !strings.Contains(strings.Join(m.renderGraphsBody(116, 35), "\n"), "Log Flow & Event Telemetry") {
		t.Fatal("graphs file-only fallback missing")
	}

	// Ingest a telemetry sample into the session store (same store wired into
	// the model) and deliver it through the live telemetry event path.
	sample := roscope.RouterTelemetrySample{
		Timestamp:  now,
		InputName:  "rtr-west-api",
		Router:     "rtr-west",
		Reachable:  true,
		BoardName:  "RB5009UG+S+IN",
		Version:    "7.15.2",
		CPULoadPct: 37,
		MemTotal:   1 << 30,
		MemFree:    700 << 20,
	}
	enriched := m.graphs.store.Ingest(sample)
	ch := make(chan roscope.TelemetryEvent, 1)
	ch <- roscope.TelemetryEvent{Sample: enriched}
	m.telemetryCh = ch
	m.telemetryGen = 7

	if _, cmd := m.Update(telemetryEventMsg{gen: 6, event: roscope.TelemetryEvent{Sample: enriched}, open: true}); cmd != nil {
		t.Fatal("stale telemetry generation should return no command")
	}
	if _, cmd := m.Update(telemetryEventMsg{gen: 7, open: false}); cmd != nil {
		t.Fatal("closed telemetry stream should return no command")
	}
	_, cmd := m.Update(telemetryEventMsg{gen: 7, event: roscope.TelemetryEvent{Sample: enriched}, open: true})
	if cmd == nil {
		t.Fatal("matching telemetry event should re-arm waitTelemetryCmd")
	}
	nextMsg, ok := cmd().(telemetryEventMsg)
	if !ok || nextMsg.gen != 7 || !nextMsg.open || nextMsg.event.Sample.Router != "rtr-west" {
		t.Fatalf("re-armed telemetry msg = %#v", nextMsg)
	}
	if _, cmd := m.Update(telemetryPollResultMsg{samples: []roscope.RouterTelemetrySample{enriched}}); cmd != nil {
		t.Fatal("telemetryPollResultMsg should not emit a command")
	}

	frame := m.RenderPlainOrStyled()
	if strings.Contains(frame, "\x1b[") {
		t.Fatal("NoColor frame contained ANSI escapes")
	}
	for _, want := range []string{"rtr-west", "CPU", "37%"} {
		if !strings.Contains(frame, want) {
			t.Errorf("graphs frame missing telemetry-derived %q:\n%s", want, frame)
		}
	}

	// Changing the poll interval via Graphs 'm' restarts telemetry and bumps gen.
	genBefore := m.telemetryGen
	pollBefore := m.graphs.pollInterval
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if m.graphs.pollInterval == pollBefore {
		t.Fatalf("graphs 'm' did not change pollInterval from %v", pollBefore)
	}
	if m.telemetryGen != genBefore+1 {
		t.Errorf("telemetryGen after poll change = %d, want %d", m.telemetryGen, genBefore+1)
	}
}

func TestNewModelMetricsIntervalConfigFallback(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	raw := `version: 1
log_dir: ` + dir + `
metrics_interval: off
header: '^(?P<timestamp>\S+) (?P<source_ip>\S+) (?P<reported_host>\S+) (?P<topics>\S+) (?P<message>.*)$'
clock_skew: 1s
default_stream: main
streams: [{name: main}, {name: alarms}]
files: [{name: edge.txt, site: branch, stream: main}]
routers: [{name: edge, hostname: edge.test, source_ip: 192.0.2.3, site: branch}]
levels: [{level: HIGH}]
severity_filters: [{name: high, levels: [HIGH]}]
toggles: [{name: mute_checks, label: Mute health checks, chip: +checks}]
rules:
  - {id: quiet, when: {enabled: mute_checks, is: {message: ping}}, disposition: hide}
  - {id: keep, disposition: show}
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	m := NewModel(context.Background(), Options{Session: s, ConfigPath: cfgPath, NoColor: true})
	defer m.cancel()
	if m.graphs.pollInterval != 0 {
		t.Fatalf("metrics_interval off fallback = %v, want 0", m.graphs.pollInterval)
	}

	mExplicit := NewModel(context.Background(), Options{Session: s, NoColor: true, MetricsInterval: 5 * time.Second})
	defer mExplicit.cancel()
	if mExplicit.graphs.pollInterval != 5*time.Second {
		t.Fatalf("explicit MetricsInterval = %v, want 5s", mExplicit.graphs.pollInterval)
	}
}

func fixtureSession(t *testing.T) *roscope.Session {
	t.Helper()
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	session, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}
