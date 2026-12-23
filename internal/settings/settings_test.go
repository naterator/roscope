package settings_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/pkg/roscope"
	"go.yaml.in/yaml/v3"
)

const samplePolicy = `# Keep this top comment intact
version: 1
log_dir: /tmp/logs
clock_skew: 5s
header: '^(?P<timestamp>\S+)\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)\s+(?P<message>.*)$'
default_stream: general
streams:
  - {name: general}
files:
  - {name: edge.log, site: lab, stream: general}
routers:
  - {name: edge, site: lab, source_ip: 192.0.2.1, hostname: edge.example}
inputs:
  - name: edge-api
    type: routeros-api
    router: edge
    site: lab
    stream: general
    address: edge.example:8729
    credentials_ref: env:EDGE_CRED
    allow_duplicate_stream: true
levels:
  - {level: INFO}
rules:
  - {id: keep, disposition: show}
`

func TestChangePreservesCommentsAndValidates(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(samplePolicy), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	// Set theme using legacy alias -> normalized to mocha.
	snap, err := settings.Change(ctx, cfgPath, "theme", "catppuccin-mocha", false, nil, nil)
	if err != nil {
		t.Fatalf("set theme failed: %v", err)
	}
	if snap.Effective.Theme != "mocha" || snap.Sources["theme"] != "file" {
		t.Fatalf("unexpected theme snapshot: %+v", snap)
	}
	// Set color and tui.default.
	if _, err := settings.Change(ctx, cfgPath, "color", "always", false, nil, nil); err != nil {
		t.Fatalf("set color failed: %v", err)
	}
	if _, err := settings.Change(ctx, cfgPath, "tui.default", "true", false, nil, nil); err != nil {
		t.Fatalf("set tui.default failed: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# Keep this top comment intact") {
		t.Fatalf("comment lost after edit:\n%s", raw)
	}
	if _, err := roscope.LoadConfig(cfgPath); err != nil {
		t.Fatalf("edited config failed full loader: %v", err)
	}

	// Render YAML and JSON with default override check.
	yml, err := settings.RenderEffective(cfgPath, []settings.Override{{Key: "theme", Value: "default", Source: "flag --theme"}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(yml), "# Resolved theme: default-light\n") {
		t.Fatalf("missing resolved variant comment:\n%s", yml)
	}
	js, err := settings.RenderEffective(cfgPath, nil, true, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(js, &parsed); err != nil {
		t.Fatalf("invalid render JSON: %v\n%s", err, js)
	}
	if parsed["theme"] != "mocha" || parsed["color"] != "always" {
		t.Fatalf("unexpected rendered JSON: %+v", parsed)
	}

	// Unset returns to default.
	snap, err = settings.Change(ctx, cfgPath, "theme", "", true, nil, nil)
	if err != nil {
		t.Fatalf("unset theme failed: %v", err)
	}
	if snap.Effective.Theme != "default" || snap.Stored["theme"].Present {
		t.Fatalf("expected default after unset: %+v", snap)
	}

	// Missing config refuses silent creation.
	missing := filepath.Join(dir, "missing.yaml")
	if _, err := settings.Change(ctx, missing, "theme", "arctic", false, nil, nil); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("expected error on missing config, got %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("should not have created missing config")
	}
}

func TestImportCertIntoYAML(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(samplePolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Edge Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	certs, err := settings.ImportCert(context.Background(), cfgPath, "edge-api", certPEM)
	if err != nil || len(certs) != 1 {
		t.Fatalf("ImportCert failed: %v len=%d", err, len(certs))
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig after ImportCert failed: %v", err)
	}
	if cfg.Inputs()[0].TLSCertB64 == "" {
		t.Fatal("expected tls_cert_b64 to be populated")
	}

	// Private key rejected.
	keyDER, _ := x509.MarshalECPrivateKey(key)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if _, err := settings.ImportCert(context.Background(), cfgPath, "edge-api", keyPEM); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("expected private key rejection, got %v", err)
	}
}

func TestEditFileValidationAndRecoveryDraft(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(samplePolicy), 0o600); err != nil {
		t.Fatal(err)
	}

	// Invalid edit must not clobber original and must retain recovery draft.
	err := settings.EditFile(context.Background(), cfgPath, func(draft string) error {
		return os.WriteFile(draft, []byte("invalid: [yaml\n"), 0o600)
	})
	if err == nil || !strings.Contains(err.Error(), "recovery draft retained") {
		t.Fatalf("expected recovery draft error, got %v", err)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(after) != samplePolicy {
		t.Fatal("original config was clobbered on failed edit")
	}

	// Valid edit replaces cleanly.
	err = settings.EditFile(context.Background(), cfgPath, func(draft string) error {
		b, _ := os.ReadFile(draft)
		return os.WriteFile(draft, []byte(strings.Replace(string(b), "version: 1", "version: 1\ntheme: arctic", 1)), 0o600)
	})
	if err != nil {
		t.Fatalf("valid EditFile failed: %v", err)
	}
	snap, err := settings.Inspect(cfgPath, nil)
	if err != nil || snap.Effective.Theme != "arctic" {
		t.Fatalf("expected arctic after EditFile: %+v %v", snap, err)
	}
}

func TestMetricsIntervalPreference(t *testing.T) {
	if got := settings.Defaults().MetricsInterval; got != "2s" {
		t.Fatalf("default metrics interval = %q, want 2s", got)
	}
	desc, ok := settings.LookupSetting("metrics-interval")
	if !ok || desc.Key != "metrics_interval" {
		t.Fatalf("metrics-interval alias lookup failed: %+v ok=%v", desc, ok)
	}
	if desc.Group != "Telemetry & Graphs" || desc.Label != "Metrics poll interval" || desc.Kind != "enum" || desc.Timing != "Applies immediately in Graphs tab" || strings.Join(desc.Options, ",") != "1s,2s,5s,10s,off" {
		t.Fatalf("unexpected metrics_interval descriptor: %+v", desc)
	}
	if _, ok := settings.LookupSetting("metrics_interval"); !ok {
		t.Fatal("canonical metrics_interval lookup failed")
	}

	for _, tc := range []struct{ key, text, want string }{
		{"metrics_interval", "1s", "1s"},
		{"metrics-interval", "2s", "2s"},
		{"metrics_interval", "5S", "5s"},
		{"metrics-interval", "10s", "10s"},
		{"metrics_interval", " off ", "off"},
	} {
		got, err := settings.ParseValue(tc.key, tc.text)
		if err != nil || got != tc.want {
			t.Errorf("ParseValue(%q, %q) = %v, %v; want %q", tc.key, tc.text, got, err, tc.want)
		}
	}
	for _, bad := range []string{"0s", "3s", "15s", "sometimes"} {
		if _, err := settings.ParseValue("metrics_interval", bad); !errors.Is(err, roscope.ErrInvalidOption) {
			t.Errorf("ParseValue(%q) error = %v, want ErrInvalidOption", bad, err)
		}
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(samplePolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	snap, err := settings.Inspect(cfgPath, nil)
	if err != nil || snap.Effective.MetricsInterval != "2s" || snap.Stored["metrics_interval"].Present {
		t.Fatalf("default snapshot: %+v err=%v", snap, err)
	}

	// Set using the hyphen alias; comments must survive.
	snap, err = settings.Change(ctx, cfgPath, "metrics-interval", "OFF", false, nil, nil)
	if err != nil {
		t.Fatalf("set metrics_interval off failed: %v", err)
	}
	if snap.Effective.MetricsInterval != "off" || snap.Stored["metrics_interval"].Value != "off" || snap.Sources["metrics_interval"] != "file" {
		t.Fatalf("unexpected snapshot after set off: %+v", snap)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# Keep this top comment intact") || !strings.Contains(string(raw), "metrics_interval:") {
		t.Fatalf("comment or metrics_interval missing after set:\n%s", raw)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil || cfg.MetricsInterval() != 0 {
		t.Fatalf("LoadConfig after set off: interval=%v err=%v", cfg.MetricsInterval(), err)
	}

	// Update existing top-level node to a duration via canonical key.
	if _, err := settings.Change(ctx, cfgPath, "metrics_interval", "10s", false, nil, nil); err != nil {
		t.Fatalf("set metrics_interval 10s failed: %v", err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "# Keep this top comment intact") {
		t.Fatalf("comment lost after update:\n%s", raw)
	}
	cfg, err = roscope.LoadConfig(cfgPath)
	if err != nil || cfg.MetricsInterval() != 10*time.Second {
		t.Fatalf("LoadConfig after set 10s: interval=%v err=%v", cfg.MetricsInterval(), err)
	}

	// RenderEffective YAML + JSON include the saved/effective interval.
	yml, err := settings.RenderEffective(cfgPath, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	var rendered struct {
		MetricsInterval string `yaml:"metrics_interval"`
	}
	if err := yaml.Unmarshal(yml, &rendered); err != nil || rendered.MetricsInterval != "10s" {
		t.Fatalf("rendered YAML metrics_interval = %q err=%v\n%s", rendered.MetricsInterval, err, yml)
	}
	js, err := settings.RenderEffective(cfgPath, nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	var jsonParsed map[string]any
	if err := json.Unmarshal(js, &jsonParsed); err != nil || jsonParsed["metrics_interval"] != "10s" {
		t.Fatalf("rendered JSON metrics_interval = %v err=%v\n%s", jsonParsed["metrics_interval"], err, js)
	}

	// Environment override is picked up with source attribution and overrides rendered output.
	env := func(k string) string {
		if k == "ROSCOPE_METRICS_INTERVAL" {
			return "off"
		}
		return ""
	}
	overrides := settings.EnvironmentOverrides(env)
	if len(overrides) != 1 || overrides[0].Key != "metrics_interval" || overrides[0].Value != "off" || overrides[0].Source != "env ROSCOPE_METRICS_INTERVAL" {
		t.Fatalf("unexpected env overrides: %+v", overrides)
	}
	snap, err = settings.Inspect(cfgPath, overrides)
	if err != nil || snap.Effective.MetricsInterval != "off" || snap.Sources["metrics_interval"] != "env ROSCOPE_METRICS_INTERVAL" || snap.File.MetricsInterval != "10s" {
		t.Fatalf("inspect with env override: %+v err=%v", snap, err)
	}
	js, err = settings.RenderEffective(cfgPath, overrides, true, false)
	if err != nil {
		t.Fatal(err)
	}
	jsonParsed = nil
	if err := json.Unmarshal(js, &jsonParsed); err != nil || jsonParsed["metrics_interval"] != "off" {
		t.Fatalf("rendered JSON with env override = %v err=%v\n%s", jsonParsed["metrics_interval"], err, js)
	}
	best := settings.InspectBestEffort(cfgPath, overrides)
	if best.Effective.MetricsInterval != "off" || best.Sources["metrics_interval"] != "env ROSCOPE_METRICS_INTERVAL" {
		t.Fatalf("best-effort override: %+v", best)
	}

	// Unset via hyphen alias returns to default and removes the top-level key.
	snap, err = settings.Change(ctx, cfgPath, "metrics-interval", "", true, nil, nil)
	if err != nil {
		t.Fatalf("unset metrics_interval failed: %v", err)
	}
	if snap.Effective.MetricsInterval != "2s" || snap.Stored["metrics_interval"].Present || snap.Sources["metrics_interval"] != "default" {
		t.Fatalf("snapshot after unset: %+v", snap)
	}
	raw, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "metrics_interval") || !strings.Contains(string(raw), "# Keep this top comment intact") {
		t.Fatalf("unexpected config after unset:\n%s", raw)
	}
	if _, err := roscope.LoadConfig(cfgPath); err != nil {
		t.Fatalf("config invalid after unset: %v", err)
	}
}
