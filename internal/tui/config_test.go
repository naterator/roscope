//go:build !plan9

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/naterator/roscope/pkg/roscope"
)

func TestConfigDrivesFilterEditorAndHistory(t *testing.T) {
	dir := t.TempDir()
	cfg, err := roscope.ParseConfig([]byte(`
version: 1
log_dir: /unused
header: '^(?P<timestamp>\S+) (?P<source_ip>\S+) (?P<reported_host>\S+) (?P<topics>\S+) (?P<message>.*)$'
clock_skew: 1s
default_stream: main
streams: [{name: main}, {name: alarms}]
files: [{name: edge.txt, site: lab, stream: main}]
routers: [{name: edge, hostname: edge.test, source_ip: 192.0.2.3, site: lab}]
levels: [{level: HIGH}]
severity_filters: [{name: high, levels: [HIGH]}]
toggles: [{name: mute, label: Mute checks}]
rules:
  - {id: quiet, when: {enabled: mute, is: {message: ping}}, disposition: hide}
  - {id: keep, disposition: show}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "edge.txt"), []byte("2026-12-20T00:00:01Z 192.0.2.3 edge.test check ping\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := NewModel(context.Background(), Options{Session: s, NoColor: true, InitialFilter: roscope.Filter{Toggles: map[string]bool{"mute": false}}})
	defer m.cancel()
	m.Update(m.loadHistoryCmd(m.gen)())
	if len(m.rows) != 1 || m.rows[0].Entry.Level != "HIGH" {
		t.Fatalf("rows: %+v", m.rows)
	}
	open := func() { m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"}) }
	open()
	if !strings.Contains(m.RenderPlainOrStyled(), "Mute checks") {
		t.Fatal("configured toggle missing")
	}
	for _, field := range []filterField{fieldSite, fieldRouter, fieldStream, fieldSeverity, fieldToggle} {
		m.filterFocus = field
		m.cycleFilterField(1)
	}
	if f := m.draftFilter; f.Site != "lab" || f.Router != "edge" || f.Stream != "main" || f.Severity != "high" || !f.Toggles["mute"] {
		t.Fatalf("choices: %+v", f)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.filter.Toggles["mute"] {
		t.Fatal("canceled edit leaked to active filter")
	}
	open()
	m.filterFocus = fieldToggle
	m.cycleFilterField(1)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.rows) != 0 || m.hiddenCount != 1 {
		t.Fatal("toggle did not reclassify buffered entry")
	}
}
