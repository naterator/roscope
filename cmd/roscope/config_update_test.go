package roscopecmd_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	roscopecmd "github.com/naterator/roscope/cmd/roscope"
	"github.com/naterator/roscope/internal/tui"
	"github.com/naterator/roscope/internal/update"
	"github.com/naterator/roscope/pkg/roscope"
)

type fakeUpdater struct {
	checkRes  update.CheckResult
	release   update.Release
	checkErr  error
	instErr   error
	checked   bool
	installed bool
	gotCurr   string
	gotTarg   string
}

func (f *fakeUpdater) Check(_ context.Context, currentVersion, targetVersion string) (update.CheckResult, update.Release, error) {
	f.checked = true
	f.gotCurr = currentVersion
	f.gotTarg = targetVersion
	return f.checkRes, f.release, f.checkErr
}

func (f *fakeUpdater) Install(_ context.Context, _ update.Release) error {
	f.installed = true
	return f.instErr
}

func makeTempCertAndKey(t *testing.T) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-router-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath := filepath.Join(dir, "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key.pem")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestStartupSplitWorksWithMissingOrBrokenConfig(t *testing.T) {
	dir := t.TempDir()
	missingPath := filepath.Join(dir, "missing.yaml")
	brokenPath := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(brokenPath, []byte("invalid: [yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		cfg  string
	}{
		{"missing", missingPath},
		{"broken", brokenPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(args ...string) (int, string, string) {
				var out, errBuf bytes.Buffer
				fu := &fakeUpdater{
					checkRes: update.CheckResult{Current: "v1.0.0", Latest: "v1.1.0", Available: true, URL: "https://github.com/naterator/roscope/releases/tag/v1.1.0"},
					release:  update.Release{Tag: "v1.1.0"},
				}
				code := roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
					Out:       &out,
					Err:       &errBuf,
					BuildInfo: &roscopecmd.BuildInfo{Version: "v1.0.0", Commit: "abc1234", BuildDate: "2026-12-21T00:00:00Z"},
					Updater:   fu,
					Env: func(k string) string {
						if k == "ROSCOPE_CONFIG" {
							return tc.cfg
						}
						return ""
					},
				})
				return code, out.String(), errBuf.String()
			}

			for _, args := range [][]string{
				{"--help"},
				{"--version"},
				{"version"},
				{"version", "--json"},
				{"update", "--check"},
				{"config", "path"},
				{"config", "theme", "list"},
				{"config", "themes"},
				{"config", "color", "list"},
				{"config", "tui-default", "list"},
			} {
				code, out, errOut := run(args...)
				if code != roscopecmd.ExitOK {
					t.Errorf("%v failed with %s config: code=%d out=%q err=%q", args, tc.name, code, out, errOut)
				}
			}
		})
	}
}

func TestConfigSubcommandsAliasesOverridesAndCertImport(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	raw := `# Preserve this comment
version: 1
log_dir: ` + dir + `
header: '^(?P<timestamp>\S+) (?P<source_ip>\S+) (?P<reported_host>\S+) (?P<topics>\S+) (?P<message>.*)$'
default_stream: general
streams: [{name: general}]
routers: [{name: edge, hostname: edge.test, source_ip: 192.0.2.1, site: lab}]
inputs:
  - name: edge-api
    type: routeros-api
    router: edge
    site: lab
    stream: general
    address: 192.0.2.1:8729
    credentials_ref: env:ROSCOPE_TEST_CREDS
levels: [{level: INFO}]
rules:
  - {id: keep, disposition: show}
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	envMap := map[string]string{"ROSCOPE_CONFIG": cfgPath}
	var editFn func(context.Context, string) error
	run := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
			Out:  &out,
			Err:  &errBuf,
			Edit: editFn,
			Env:  func(k string) string { return envMap[k] },
		})
		return code, out.String(), errBuf.String()
	}

	// config path & alias 'co path'
	code, out, errOut := run("co", "path")
	if code != 0 || strings.TrimSpace(out) != cfgPath {
		t.Fatalf("co path: %d out=%q err=%q", code, out, errOut)
	}

	// Set theme via alias catppuccin-mocha -> canonical mocha.
	code, _, errOut = run("config", "theme", "set", "catppuccin-mocha")
	if code != 0 {
		t.Fatalf("theme set failed: %d %s", code, errOut)
	}
	code, out, _ = run("config", "theme", "get")
	if code != 0 || strings.TrimSpace(out) != "mocha" {
		t.Fatalf("theme get = %q, want mocha", out)
	}

	// Hidden get/set/unset aliases (g/s/u) and tui.default dotted alias.
	code, _, errOut = run("config", "s", "tui.default", "true")
	if code != 0 {
		t.Fatalf("config s tui.default true failed: %d %s", code, errOut)
	}
	code, out, _ = run("config", "tui.default", "get")
	if code != 0 || strings.TrimSpace(out) != "true" {
		t.Fatalf("tui.default get = %q, want true", out)
	}

	// Environment override warning on stderr.
	envMap["ROSCOPE_THEME"] = "nord"
	code, _, errOut = run("config", "theme", "set", "dracula")
	if code != 0 || !strings.Contains(errOut, "theme remains overridden by ROSCOPE_THEME") {
		t.Fatalf("expected override warning, got code=%d err=%q", code, errOut)
	}
	delete(envMap, "ROSCOPE_THEME")

	// Reset theme via unset -> default, and render includes # Resolved theme:.
	code, _, errOut = run("config", "u", "theme")
	if code != 0 {
		t.Fatalf("config u theme failed: %d %s", code, errOut)
	}
	code, out, errOut = run("config", "r")
	if code != 0 || !strings.Contains(out, "# Resolved theme: default-dark") || !strings.Contains(out, "# Preserve this comment") {
		t.Fatalf("config r failed: %d err=%q\n%s", code, errOut, out)
	}
	// Render JSON never expands credentials_ref.
	code, out, errOut = run("config", "render", "--json")
	if code != 0 || !strings.Contains(out, "env:ROSCOPE_TEST_CREDS") {
		t.Fatalf("config render --json failed: %d err=%q\n%s", code, errOut, out)
	}

	// Import PEM certificate into edge-api, and reject private key.
	certPath, keyPath := makeTempCertAndKey(t)
	code, _, errOut = run("config", "import-cert", "edge-api", keyPath)
	if code != roscopecmd.ExitUsage || !strings.Contains(strings.ToLower(errOut), "private key") {
		t.Fatalf("expected private key rejection, got code=%d err=%q", code, errOut)
	}
	code, out, errOut = run("config", "import-cert", "edge-api", certPath)
	if code != 0 || !strings.Contains(out, "Imported 1 certificate(s)") {
		t.Fatalf("import-cert failed: %d out=%q err=%q", code, out, errOut)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reloading config after import-cert failed: %v", err)
	}
	if cfg.Inputs()[0].TLSCertB64 == "" {
		t.Fatalf("expected tls_cert_b64 stored on edge-api")
	}

	// config edit validates before replacing.
	editFn = func(_ context.Context, draft string) error {
		data, err := os.ReadFile(draft)
		if err != nil {
			return err
		}
		return os.WriteFile(draft, append(data, []byte("\ncolor: never\n")...), 0o600)
	}
	code, _, errOut = run("config", "e")
	if code != 0 {
		t.Fatalf("config edit failed: %d %s", code, errOut)
	}
	code, out, _ = run("config", "color", "get")
	if code != 0 || strings.TrimSpace(out) != "never" {
		t.Fatalf("color after edit = %q, want never", out)
	}
}

func TestConfigThemeListMatchesNotesExactOutput(t *testing.T) {
	if _, err := exec.LookPath("notes"); err != nil {
		t.Skip("notes CLI not installed for parity check")
	}
	notesOut, err := exec.Command("notes", "--no-color", "--config", filepath.Join(t.TempDir(), "none.toml"), "config", "theme", "list").Output()
	if err != nil {
		t.Fatalf("notes config theme list failed: %v", err)
	}

	var out, errBuf bytes.Buffer
	code := roscopecmd.Run(context.Background(), []string{"--no-color", "config", "theme", "list"}, roscopecmd.Deps{
		Out: &out,
		Err: &errBuf,
		Env: func(k string) string {
			if k == "ROSCOPE_CONFIG" {
				return filepath.Join(t.TempDir(), "none.yaml")
			}
			return ""
		},
	})
	if code != 0 {
		t.Fatalf("roscope config theme list failed: %d %s", code, errBuf.String())
	}
	if out.String() != string(notesOut) {
		t.Fatalf("theme list mismatch vs notes:\ngot:\n%s\nwant:\n%s", out.String(), string(notesOut))
	}
}

func TestTUIDefaultLaunchAndANSIControl(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	src, err := os.ReadFile("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, append(src, []byte("\ntheme: dracula\ntui:\n  default: true\n")...), 0o600); err != nil {
		t.Fatal(err)
	}

	// Bare invocation on TTY with tui.default=true launches TUI with dracula theme!
	var launched bool
	var gotOpts tui.Options
	var out, errBuf bytes.Buffer
	code := roscopecmd.Run(context.Background(), []string{"--dir", testdataDir(t)}, roscopecmd.Deps{
		Out:      &out,
		Err:      &errBuf,
		IsInTTY:  func() bool { return true },
		IsOutTTY: func() bool { return true },
		RunTUI: func(_ context.Context, opts tui.Options) error {
			launched = true
			gotOpts = opts
			return nil
		},
		Env: func(k string) string {
			if k == "ROSCOPE_CONFIG" {
				return cfgPath
			}
			return ""
		},
	})
	if code != 0 || !launched || gotOpts.ThemeID != "dracula" || gotOpts.ConfigPath != cfgPath {
		t.Fatalf("tui.default TTY launch failed: code=%d launched=%v opts=%+v err=%s", code, launched, gotOpts, errBuf.String())
	}

	// Bare invocation on non-TTY with tui.default=true prints help, NEVER launches TUI.
	launched = false
	out.Reset()
	errBuf.Reset()
	code = roscopecmd.Run(context.Background(), nil, roscopecmd.Deps{
		Out: &out, Err: &errBuf,
		RunTUI: func(_ context.Context, _ tui.Options) error { launched = true; return nil },
		Env: func(k string) string {
			if k == "ROSCOPE_CONFIG" {
				return cfgPath
			}
			return ""
		},
	})
	if code != 0 || launched || !strings.Contains(out.String(), "Available Commands:") {
		t.Fatalf("non-TTY bare launch: code=%d launched=%v out=%q", code, launched, out.String())
	}

	// Themed help under --color always has ANSI; machine JSON under --color always has ZERO ANSI!
	out.Reset()
	errBuf.Reset()
	code = roscopecmd.Run(context.Background(), []string{"--color", "always", "--theme", "dracula", "--help"}, roscopecmd.Deps{
		Out: &out, Err: &errBuf,
		Env: func(k string) string {
			if k == "ROSCOPE_CONFIG" {
				return cfgPath
			}
			return ""
		},
	})
	if code != 0 || !strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("expected themed ANSI help under --color always: code=%d out=%q", code, out.String())
	}

	for _, args := range [][]string{
		{"--color", "always", "--theme", "dracula", "history", "--dir", testdataDir(t), "--json"},
		{"--color", "always", "--theme", "dracula", "history", "--dir", testdataDir(t), "--jsonl"},
		{"--color", "always", "--theme", "dracula", "history", "--dir", testdataDir(t), "--fields", "id,router"},
		{"--color", "always", "--theme", "dracula", "version", "--json"},
		{"--color", "always", "--theme", "dracula", "config", "path"},
		{"--color", "always", "--theme", "dracula", "config", "theme", "get"},
		{"--color", "always", "--theme", "dracula", "config", "render"},
		{"--color", "always", "--theme", "dracula", "config", "render", "--json"},
	} {
		out.Reset()
		errBuf.Reset()
		code = roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
			Out: &out, Err: &errBuf,
			IsOutTTY: func() bool { return true },
			Env: func(k string) string {
				if k == "ROSCOPE_CONFIG" {
					return cfgPath
				}
				return ""
			},
		})
		if code != 0 || strings.Contains(out.String(), "\x1b[") {
			t.Fatalf("machine output leaked ANSI for %v: code=%d out=%q err=%q", args, code, out.String(), errBuf.String())
		}
	}
}

func TestUpdateAndVersionCommandsParity(t *testing.T) {
	runUpdate := func(ver string, fu *fakeUpdater, args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := roscopecmd.Run(context.Background(), append([]string{"update"}, args...), roscopecmd.Deps{
			Out:       &out,
			Err:       &errBuf,
			BuildInfo: &roscopecmd.BuildInfo{Version: ver, Commit: "deadbeef", BuildDate: "2026-12-21T00:00:00Z"},
			Updater:   fu,
			Env:       func(string) string { return "" },
		})
		return code, out.String(), errBuf.String()
	}

	// Dev build requires --version for replacement.
	fu := &fakeUpdater{}
	code, _, errOut := runUpdate("dev", fu)
	if code != roscopecmd.ExitUsage || !strings.Contains(errOut, "development binary requires --version") {
		t.Fatalf("dev replace: code=%d err=%q", code, errOut)
	}
	if fu.checked || fu.installed {
		t.Fatalf("dev refusal should not invoke updater")
	}

	// Invalid semver tag rejected.
	code, _, errOut = runUpdate("v1.0.0", fu, "--version", "not-a-tag")
	if code != roscopecmd.ExitUsage || !strings.Contains(errOut, "MAJOR.MINOR.PATCH") {
		t.Fatalf("bad version: code=%d err=%q", code, errOut)
	}

	// --check reports availability without installing.
	fu = &fakeUpdater{
		checkRes: update.CheckResult{Current: "v1.0.0", Latest: "v1.2.0", Available: true, URL: "https://github.com/naterator/roscope/releases/tag/v1.2.0"},
		release:  update.Release{Tag: "v1.2.0"},
	}
	code, out, errOut := runUpdate("v1.0.0", fu, "--check", "--json")
	if code != 0 || fu.installed {
		t.Fatalf("--check failed: code=%d installed=%v err=%q", code, fu.installed, errOut)
	}
	var payload struct {
		update.CheckResult
		Installed bool `json:"installed"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil || !payload.Available || payload.Installed {
		t.Fatalf("unexpected --check --json: %s (err=%v)", out, err)
	}

	// Full install invokes Install and prints installed v1.2.0.
	code, out, errOut = runUpdate("v1.0.0", fu)
	if code != 0 || !fu.installed || !strings.Contains(out, "installed v1.2.0") {
		t.Fatalf("update install failed: code=%d installed=%v out=%q err=%q", code, fu.installed, out, errOut)
	}
}

func TestSetupAPIWizardWithCertImport(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roscope", "config.yaml")
	certPath, _ := makeTempCertAndKey(t)
	answers := strings.Join([]string{
		"branch",
		"edge0",
		"edge0.example.com:8729",
		"env:ROSCOPE_EDGE0",
		certPath,
		"edge0.example.com",
		"n", // another endpoint?
		"y", // flag integrity?
		"y", // group repeats?
		"y", // save?
		"",
	}, "\n")

	var out, errBuf bytes.Buffer
	code := roscopecmd.Run(context.Background(), []string{"setup", "--api"}, roscopecmd.Deps{
		In:       strings.NewReader(answers),
		Out:      &out,
		Err:      &errBuf,
		IsInTTY:  func() bool { return true },
		IsOutTTY: func() bool { return true },
		Env: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return dir
			}
			return ""
		},
	})
	if code != 0 || !strings.Contains(errBuf.String(), "Imported 1 certificate(s)") {
		t.Fatalf("setup --api failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("setup --api wrote invalid config: %v", err)
	}
	if len(cfg.Inputs()) != 1 || cfg.Inputs()[0].TLSCertB64 == "" || cfg.Inputs()[0].ServerName != "edge0.example.com" {
		t.Fatalf("unexpected setup --api inputs: %+v", cfg.Inputs())
	}
}

func TestConfigMetricsIntervalCLI(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	raw := `# Preserve this comment
version: 1
log_dir: ` + dir + `
clock_skew: 5s
header: '^(?P<timestamp>\S+) (?P<source_ip>\S+) (?P<reported_host>\S+) (?P<topics>\S+) (?P<message>.*)$'
default_stream: general
streams: [{name: general}]
routers: [{name: edge, hostname: edge.test, source_ip: 192.0.2.1, site: lab}]
files:
  - {name: edge.log, site: lab, stream: general}
levels: [{level: INFO}]
rules:
  - {id: keep, disposition: show}
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	envMap := map[string]string{"ROSCOPE_CONFIG": cfgPath}
	run := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
			Out: &out,
			Err: &errBuf,
			Env: func(k string) string { return envMap[k] },
		})
		return code, out.String(), errBuf.String()
	}

	// Default get via canonical command, alias, and hidden get helpers.
	for _, args := range [][]string{
		{"config", "metrics-interval", "get"},
		{"config", "metrics_interval", "get"},
		{"config", "get", "metrics_interval"},
		{"config", "get", "metrics-interval"},
	} {
		code, out, errOut := run(args...)
		if code != 0 || strings.TrimSpace(out) != "2s" {
			t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errOut)
		}
	}

	// List options.
	code, out, errOut := run("config", "metrics-interval", "list")
	if code != 0 || out != "1s\n2s\n5s\n10s\noff\n" {
		t.Fatalf("metrics-interval list: code=%d out=%q err=%q", code, out, errOut)
	}

	// Set via alias, check file/comment/load.
	code, _, errOut = run("config", "metrics_interval", "set", "off")
	if code != 0 {
		t.Fatalf("metrics_interval set off failed: code=%d err=%q", code, errOut)
	}
	rawAfter, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(rawAfter), "# Preserve this comment") || !strings.Contains(string(rawAfter), "metrics_interval:") {
		t.Fatalf("comment or metrics_interval missing:\n%s", rawAfter)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil || cfg.MetricsInterval() != 0 {
		t.Fatalf("LoadConfig after set off: interval=%v err=%v", cfg.MetricsInterval(), err)
	}
	code, out, errOut = run("config", "metrics-interval", "get")
	if code != 0 || strings.TrimSpace(out) != "off" {
		t.Fatalf("get after set off: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = run("config", "get", "metrics-interval")
	if code != 0 || strings.TrimSpace(out) != "off" {
		t.Fatalf("hidden get after set off: code=%d out=%q err=%q", code, out, errOut)
	}

	// Invalid values rejected.
	code, _, errOut = run("config", "metrics-interval", "set", "3s")
	if code != roscopecmd.ExitUsage || !strings.Contains(errOut, "metrics_interval") {
		t.Fatalf("invalid set: code=%d err=%q", code, errOut)
	}
	// Hidden set with alias works too.
	code, _, errOut = run("config", "set", "metrics-interval", "5s")
	if code != 0 {
		t.Fatalf("hidden set failed: code=%d err=%q", code, errOut)
	}
	code, out, _ = run("config", "metrics-interval", "get")
	if code != 0 || strings.TrimSpace(out) != "5s" {
		t.Fatalf("get after hidden set: code=%d out=%q", code, out)
	}

	// Environment override applies and warns when saving.
	envMap["ROSCOPE_METRICS_INTERVAL"] = "10s"
	code, out, errOut = run("config", "metrics-interval", "get")
	if code != 0 || strings.TrimSpace(out) != "10s" {
		t.Fatalf("get with env override: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = run("config", "metrics-interval", "set", "1s")
	if code != 0 || !strings.Contains(errOut, "metrics_interval remains overridden by ROSCOPE_METRICS_INTERVAL") {
		t.Fatalf("expected env override warning: code=%d err=%q", code, errOut)
	}
	delete(envMap, "ROSCOPE_METRICS_INTERVAL")
	code, out, _ = run("config", "metrics-interval", "get")
	if code != 0 || strings.TrimSpace(out) != "1s" {
		t.Fatalf("get after env removed: code=%d out=%q", code, out)
	}

	// Hidden unset returns to default and drops the key while preserving comments.
	code, _, errOut = run("config", "unset", "metrics-interval")
	if code != 0 {
		t.Fatalf("hidden unset failed: code=%d err=%q", code, errOut)
	}
	code, out, _ = run("config", "metrics-interval", "get")
	if code != 0 || strings.TrimSpace(out) != "2s" {
		t.Fatalf("get after unset: code=%d out=%q", code, out)
	}
	rawAfter, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(rawAfter), "metrics_interval") || !strings.Contains(string(rawAfter), "# Preserve this comment") {
		t.Fatalf("unexpected config after unset:\n%s", rawAfter)
	}
	if _, err := roscope.LoadConfig(cfgPath); err != nil {
		t.Fatalf("config invalid after unset: %v", err)
	}
}
