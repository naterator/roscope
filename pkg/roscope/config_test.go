package roscope_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/naterator/roscope/pkg/roscope"
)

const labPolicy = `
version: 1
log_dir: /unused
clock_skew: 1s
header: '^(?P<timestamp>\S+) (?P<reported_host>\S+) (?P<source_ip>\S+) (?P<topics>\S+) (?P<message>.*)$'
default_stream: events
streams: [{name: events}, {name: trace, include_if: verbose}]
files:
  - {name: core.txt, site: north, stream: events}
  - {name: extra.txt, site: north, stream: trace}
routers:
  - {name: border, hostname: r.example, site: north, source_ip: 192.0.2.8}
toggles:
  - {name: verbose, label: Include trace}
  - {name: quiet, label: Hide checks, default: true}
redact: [{pattern: 'token=\S+', replacement: 'token=***'}]
normalize: [{pattern: '\d+', replacement: '#'}]
extractors: [{pattern: '^fan (?P<fan_id>\d+) (?P<state>\w+)', action: 'fan_${state}'}]
levels:
  - {level: ALARM, when: {is: {state: down}}}
  - {level: INFO}
severity_filters: [{name: urgent, levels: [ALARM]}]
critical: {is: {level: ALARM}}
trackers: [{name: fan, label: Fan}]
rules:
  - {id: fault, when: {is: {action: fan_down}}, disposition: show, start: fan, reason: 'Fan ${fan_id} down'}
  - {id: recovery, when: {is: {state: up}}, disposition: show, end: fan}
  - {id: poll, when: {enabled: quiet, is: {message: check}}, disposition: hide}
  - id: temp
    when: {topics: [sensor], match: {message: '^temp'}}
    disposition: group
    group: {by: [router, primary_topic], window: 10s, summary: '${router} ${count} readings'}
  - {id: keep, disposition: show}
`

func TestDifferentNetwork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	dir := t.TempDir()
	cfg, err := roscope.ParseConfig([]byte(labPolicy))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, lines ...string) {
		t.Helper()
		var body strings.Builder
		for _, line := range lines {
			body.WriteString("2026-12-20T00:00:" + line[:2] + "Z r.example 192.0.2.8 sensor " + line[3:] + "\n")
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("core.txt-20261219", "00 archived")
	write("core.txt", "01 fan 3 down token=secret", "02 check", "03 fan 3 up", "04 temp 2", "05 temp 3", "11 temp 4")
	write("extra.txt", "12 extra")
	write("alpha.log", "13 must never read")
	s, err := roscope.Open(ctx, roscope.Options{LogDir: dir, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := s.History(ctx, roscope.Filter{Site: "north", Router: "R.EXAMPLE"})
	if err != nil || res.TotalParsed != 7 || len(res.Rows) != 5 || res.HiddenCount != 1 || res.Rows[1].Entry.RuleReason != "Fan 3 down" || res.Rows[3].Summary != "border 2 readings" || res.Trackers["fan"].TotalOffline != 2*time.Second {
		t.Fatalf("custom history: %+v %v", res, err)
	}
	data, err := json.Marshal(res)
	if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), "printer_disconnects") {
		t.Fatalf("unexpected export: %s %v", data, err)
	}
	one, err := s.History(ctx, roscope.Filter{Severity: "urgent"})
	if err != nil || len(one.Rows) != 1 || one.Rows[0].Entry.Level != "ALARM" {
		t.Fatalf("severity filter: %+v %v", one, err)
	}
	if _, err := s.History(ctx, roscope.Filter{Router: "edge0"}); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("foreign router accepted: %v", err)
	}
	f := roscope.Filter{Toggles: map[string]bool{"quiet": false, "verbose": true}}
	stats, err := s.Stats(ctx, f, nil)
	if err != nil || stats.TotalParsed != 8 || stats.VisibleRows != 7 || stats.TopRemaining[0].Pattern != "temp #" {
		t.Fatalf("stats: %+v %v", stats, err)
	}
	report, err := s.ReplayReport(ctx, f)
	if err != nil || report.CriticalCount != 1 || report.StreamLines["trace"] != 1 || report.StreamLines["events"] != 7 || report.DebugLines != nil {
		t.Fatalf("report: %+v %v", report, err)
	}
	events, err := s.Watch(ctx, f, false)
	if err != nil {
		t.Fatal(err)
	}
	var sawToggle, sawGroup bool
	for ev := range events {
		if ev.Row == nil {
			continue
		}
		if ev.Row.Entry.RuleID == "keep" && ev.Row.Summary == "check" {
			sawToggle = true
		}
		if ev.Updated && ev.Row.Summary == "border 2 readings" {
			sawGroup = true
		}
		if ev.Row.Summary == "extra" && sawToggle && sawGroup {
			return
		}
	}
	t.Fatal("live tail did not use the same toggles, groups and stream inventory")
}

func TestConfigurationIsRequiredAndStrict(t *testing.T) {
	if _, err := roscope.Open(context.Background(), roscope.Options{}); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatal("opened session without policy")
	}
	for _, change := range [][2]string{
		{"version: 1", "version: 2"}, {"version: 1", "version: 1\nversion: 1"}, {"clock_skew", "unknown_field"},
		{"core.txt", "../core.txt"}, {"name: extra.txt", "name: core.txt"}, {"stream: trace", "stream: alternate"},
		{"clock_skew: 1s", "clock_skew: -1s"}, {"disposition: hide", "disposition: drop"}, {"enabled: quiet", "enabled: unknown"},
		{"is: {action: fan_down}", "is: {typo: fan_down}"}, {"window: 10s", "window: 0s"}, {"start: fan", "start: missing"},
		{"${fan_id} down", "${bad} down"}, {"^temp", "["}, {"id: keep", "id: keep, when: {topics: [sensor]}"},
		{"default_stream: events", "default_stream: missing"}, {"(?P<topics>", "(?P<typo>"}, {"toggles:", "---\ntoggles:"},
	} {
		data := strings.Replace(labPolicy, change[0], change[1], 1)
		if _, err := roscope.ParseConfig([]byte(data)); !errors.Is(err, roscope.ErrInvalidOption) {
			t.Errorf("accepted %q: %v", change, err)
		}
	}
}

func TestPairWindowAndKeysComeFromYAML(t *testing.T) {
	data, err := os.ReadFile("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range []string{"1s", "4s"} {
		policy := strings.NewReplacer("window: 2s", "window: "+window, "dnssync", "botuser", "192.0.2.9", "203.0.113.80").Replace(string(data))
		cfg, err := roscope.ParseConfig([]byte(policy))
		if err != nil {
			t.Fatal(err)
		}
		var entries []roscope.Entry
		for _, line := range []string{"01 via api", "04 from 203.0.113.80 via rest-api"} {
			raw := "2026-12-20T00:00:" + line[:2] + "Z source=192.0.2.10 host=edge0.alpha.example.net tag=system,info,account user botuser logged in " + line[3:]
			e := cfg.ParseLine(raw, roscope.SourceLocation{File: "alpha.log"})
			e.ID = line[:2]
			entries = append(entries, e)
		}
		cfg.NewClassifier(roscope.Filter{}).ClassifyBatch(entries)
		for _, e := range entries {
			if (e.Disposition == "hide") != (window == "4s") || (e.PairedWithID != "") != (window == "4s") {
				t.Errorf("window %s: %+v", window, e)
			}
		}
	}
}

func TestConfigMetricsInterval(t *testing.T) {
	cfg, err := roscope.ParseConfig([]byte(labPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if roscope.DefaultMetricsInterval != 2*time.Second {
		t.Fatalf("DefaultMetricsInterval = %v, want 2s", roscope.DefaultMetricsInterval)
	}
	if got := cfg.MetricsInterval(); got != roscope.DefaultMetricsInterval {
		t.Fatalf("default metrics interval = %v, want %v", got, roscope.DefaultMetricsInterval)
	}

	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{`""`, roscope.DefaultMetricsInterval},
		{"1s", time.Second},
		{"2s", 2 * time.Second},
		{"5s", 5 * time.Second},
		{"10s", 10 * time.Second},
		{"10S", 10 * time.Second},
		{"off", 0},
		{" OFF ", 0},
		{`"OFF"`, 0},
	} {
		data := strings.Replace(labPolicy, "version: 1", "version: 1\nmetrics_interval: "+tc.raw, 1)
		cfg, err := roscope.ParseConfig([]byte(data))
		if err != nil {
			t.Fatalf("metrics_interval %s: %v", tc.raw, err)
		}
		if got := cfg.MetricsInterval(); got != tc.want {
			t.Errorf("metrics_interval %s = %v, want %v", tc.raw, got, tc.want)
		}
	}

	for _, bad := range []string{"0s", "3s", "15s", "500ms", "sometimes"} {
		data := strings.Replace(labPolicy, "version: 1", "version: 1\nmetrics_interval: "+bad, 1)
		if _, err := roscope.ParseConfig([]byte(data)); !errors.Is(err, roscope.ErrInvalidOption) {
			t.Errorf("metrics_interval %q accepted: %v", bad, err)
		}
	}
}
