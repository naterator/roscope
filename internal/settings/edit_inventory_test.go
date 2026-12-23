package settings

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naterator/roscope/pkg/roscope"
)

func TestApplyInventoryPreservesCommentsAndCustomRules(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	initial := `# Top-level user comment
version: 1
theme: dracula
log_dir: /var/log/routers
clock_skew: 5s
header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'
default_stream: general
streams:
  - {name: general}
routers:
  - {name: edge0, site: alpha, hostname: edge0.example.net, source_ip: 192.0.2.1}
inputs:
  - name: edge0-api
    type: routeros-api
    router: edge0
    site: alpha
    stream: general
    address: edge0.example.net:8729
    credentials_ref: keychain:roscope/edge0
    recent_entries: 500
skip_topics: [info, warning]
levels:
  - {level: WARN, when: {topics: [warning]}}
  - {level: INFO}
# Keep my custom rule comment
rules:
  - id: custom-keep
    disposition: show
    reason: Custom user rule
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Add a second API router, clear log_dir, and update metrics_interval.
	upd := InventoryUpdate{
		LogDir: "",
		Inputs: []roscope.InputSpec{
			{
				Name:           "edge0-api",
				Type:           roscope.InputRouterOSAPI,
				Router:         "edge0",
				Site:           "alpha",
				Stream:         "general",
				Address:        "edge0.example.net:8729",
				CredentialsRef: "keychain:roscope/edge0",
				RecentEntries:  500,
			},
			{
				Name:           "edge1-api",
				Type:           roscope.InputRouterOSAPI,
				Router:         "edge1",
				Site:           "alpha",
				Stream:         "general",
				Address:        "edge1.example.net:8729",
				CredentialsRef: "keychain:roscope/edge1",
				RecentEntries:  1000,
				FallbackREST:   true,
			},
		},
		Routers: []roscope.RouterSpec{
			{Name: "edge0", Site: "alpha", Hostname: "edge0.example.net", SourceIP: "192.0.2.1"},
		},
		UpdatePrefs:     true,
		Theme:           "dracula",
		Color:           "auto",
		TUIDefault:      true,
		MetricsInterval: "5s",
	}

	snap, err := ApplyInventory(context.Background(), cfgPath, upd, nil)
	if err != nil {
		t.Fatalf("ApplyInventory failed: %v", err)
	}
	if snap.Effective.Theme != "dracula" || !snap.Effective.TUIDefault || snap.Effective.MetricsInterval != "5s" {
		t.Fatalf("unexpected effective prefs: %+v", snap.Effective)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"# Top-level user comment", "# Keep my custom rule comment", "custom-keep", "edge1-api", "metrics_interval: 5s", "default: true"} {
		if !strings.Contains(text, want) {
			t.Errorf("updated YAML missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "log_dir:") {
		t.Errorf("expected cleared log_dir to be removed:\n%s", text)
	}

	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig after ApplyInventory failed: %v", err)
	}
	if len(cfg.Inputs()) != 2 {
		t.Fatalf("expected 2 inputs after update, got %d", len(cfg.Inputs()))
	}

	// Reject invalid update (removing all inputs and files) without modifying disk.
	beforeFail := text
	_, err = ApplyInventory(context.Background(), cfgPath, InventoryUpdate{}, nil)
	if err == nil {
		t.Fatal("expected error when removing all inputs and files")
	}
	afterFail, _ := os.ReadFile(cfgPath)
	if string(afterFail) != beforeFail {
		t.Fatal("failed ApplyInventory modified config file on disk")
	}
}
