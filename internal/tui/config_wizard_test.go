//go:build !plan9

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

func TestReentrantConfigWizardAddEditTestDeleteAndHotReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	initial := `# Keep my header comment
version: 1
theme: default
log_dir: ` + dir + `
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
# Custom rule must survive wizard edits
rules:
  - id: keep-all
    disposition: show
    reason: Keep everything
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	m := NewModel(context.Background(), Options{
		Session:    sess,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	// Open Settings tab and launch Configuration Wizard from @wizard row.
	m.goToTab(tabSettings)
	rows := m.settingsRows()
	wizIdx := -1
	for i, r := range rows {
		if r.key == "@wizard" {
			wizIdx = i
			break
		}
	}
	if wizIdx < 0 {
		t.Fatal("missing @wizard row in Settings tab")
	}
	m.settings.selected = wizIdx
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.wizard == nil || !m.settingsHasModal() {
		t.Fatal("Enter on @wizard did not open Configuration Wizard modal")
	}

	// Inject deterministic credential saver and connection tester.
	var savedCreds []string
	m.wizard.saveCred = func(_ context.Context, ref string, cred roscope.Credential) error {
		savedCreds = append(savedCreds, ref+"="+cred.Username+":"+cred.Password)
		return nil
	}
	m.wizard.testConn = func(_ context.Context, spec roscope.InputSpec, cred *roscope.Credential, _ roscope.SessionInputOptions) (string, error) {
		if cred == nil || cred.Username != "mon" {
			return "", roscope.ErrAuthFailed
		}
		return "Connected via API-SSL (RouterOS 7.16.2 · RB5009)", nil
	}

	// Overview should pre-populate existing edge0-api input and log_dir.
	overview := ansi.Strip(m.RenderPlainOrStyled())
	for _, want := range []string{"Configuration Wizard", "edge0-api", "edge0.example.net:8729", "Add RouterOS"} {
		if !strings.Contains(overview, want) {
			t.Errorf("wizard overview missing %q:\n%s", want, overview)
		}
	}

	// Press 'a' to add a second router (edge1), fill fields, run live Test Connection (Ctrl+T), and save (Ctrl+S).
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if m.wizard.step != wizStepRouterForm {
		t.Fatalf("expected wizStepRouterForm after 'a', got %v", m.wizard.step)
	}
	m.Update(tea.PasteMsg{Content: "edge1"}) // focus starts on Router ID
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.PasteMsg{Content: "edge1.example.net"}) // Address (auto-appends :8729)
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})          // Credentials ref (auto host default)
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})          // Update username
	m.Update(tea.PasteMsg{Content: "mon"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // Update password
	m.Update(tea.PasteMsg{Content: "pw123"})

	// Test Connection via Ctrl+T -> execute returned Cmd and feed result msg.
	_, testCmd := m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if testCmd == nil {
		t.Fatal("Ctrl+T did not return async connection test command")
	}
	m.Update(testCmd())
	if m.wizard.testIsError || !strings.Contains(m.wizard.testStatus, "RouterOS 7.16.2") {
		t.Fatalf("unexpected connection test result: err=%v status=%q", m.wizard.testIsError, m.wizard.testStatus)
	}

	// Commit router form via Ctrl+S.
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.wizard.step != wizStepOverview || len(m.wizard.inputs) != 2 {
		t.Fatalf("expected 2 inputs on overview after adding edge1, step=%v len=%d err=%q", m.wizard.step, len(m.wizard.inputs), m.wizard.errText)
	}

	// Clear log_dir via 'l' -> Ctrl+U -> Enter.
	m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.wizard.logDir != "" {
		t.Fatalf("expected cleared logDir, got %q", m.wizard.logDir)
	}

	// Delete edge0-api (index 1 in overview items: 0=logdir, 1=edge0-api) via 'd' -> 'y'.
	m.wizard.cursor = 1
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if !m.wizard.confirmDel {
		t.Fatal("pressing 'd' on edge0-api did not prompt delete confirmation")
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if len(m.wizard.inputs) != 1 || m.wizard.inputs[0].Name != "edge1-api" {
		t.Fatalf("unexpected inputs after deleting edge0-api: %+v", m.wizard.inputs)
	}

	// Open Review & Save ('s'), verify YAML syntax highlighting & preserved comments, then confirm ('enter').
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.wizard.step != wizStepReview {
		t.Fatalf("expected wizStepReview after 's', got %v (err=%q)", m.wizard.step, m.wizard.errText)
	}
	reviewFrame := m.RenderPlainOrStyled()
	if !strings.Contains(reviewFrame, "\x1b[") {
		t.Error("review YAML preview missing ANSI syntax colors")
	}
	reviewPlain := ansi.Strip(reviewFrame)
	if !strings.Contains(reviewPlain, "Review & Save Configuration") || !strings.Contains(reviewPlain, "edge1-api") {
		t.Fatalf("review frame missing expected content:\n%s", reviewPlain)
	}

	// Confirm save -> closes wizard and returns reload Cmd.
	_, reloadCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.wizard != nil {
		t.Fatal("wizard stayed open after save")
	}
	if reloadCmd == nil {
		t.Fatal("save did not return hot-reload command")
	}
	m.Update(reloadCmd())

	wantCredRef := roscope.DefaultCredentialsRef("edge1", dir)
	if len(savedCreds) != 1 || savedCreds[0] != wantCredRef+"=mon:pw123" {
		t.Fatalf("unexpected saved credentials: %+v (want %s=mon:pw123)", savedCreds, wantCredRef)
	}
	if m.noticeText != "Configuration saved and reloaded" {
		t.Fatalf("noticeText = %q, want Configuration saved and reloaded", m.noticeText)
	}
	if len(m.session.Config().Inputs()) != 1 || m.session.Config().Inputs()[0].Name != "edge1-api" {
		t.Fatalf("reloaded session did not reflect new inputs: %+v", m.session.Config().Inputs())
	}

	// Verify disk file preserved comments and custom rules while updating inventory.
	diskBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	disk := string(diskBytes)
	for _, want := range []string{"# Keep my header comment", "# Custom rule must survive wizard edits", "keep-all", "edge1-api", "edge1.example.net:8729"} {
		if !strings.Contains(disk, want) {
			t.Errorf("saved disk YAML missing %q:\n%s", want, disk)
		}
	}
	if strings.Contains(disk, "edge0-api") || strings.Contains(disk, "log_dir:") {
		t.Errorf("saved disk YAML still contains deleted edge0-api or cleared log_dir:\n%s", disk)
	}

	// Also verify direct :setup palette command opens the wizard cleanly.
	m.openPalette()
	m.palette.query = ":setup"
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.wizard == nil {
		t.Fatal(":setup palette command did not open Configuration Wizard")
	}
	// Verify exact geometry in both TrueColor and NoColor.
	for _, sz := range [][2]int{{80, 24}, {120, 36}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		out := m.RenderPlainOrStyled()
		lines := strings.Split(out, "\n")
		if len(lines) != sz[1] {
			t.Errorf("wizard %dx%d height=%d want %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, l := range lines {
			if cw := ansi.StringWidth(l); cw != sz[0] {
				t.Errorf("wizard %dx%d row %d width=%d want %d", sz[0], sz[1], i, cw, sz[0])
			}
		}
	}
}

func TestConfigWizardStorageSwitchPrunesStalePendingCreds(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	initial := `version: 1
theme: default
clock_skew: 5s
default_stream: general
streams:
  - {name: general}
inputs:
  - name: edge0-api
    type: routeros-api
    router: edge0
    site: alpha
    stream: general
    address: edge0.example.net:8729
    credentials_ref: keychain:roscope/edge0
    recent_entries: 500
  - name: edge1-api
    type: routeros-api
    router: edge1
    site: alpha
    stream: general
    address: edge1.example.net:8729
    credentials_ref: keychain:roscope/edge1
    recent_entries: 500
skip_topics: [info]
levels:
  - {level: INFO}
rules:
  - id: keep-all
    disposition: show
    reason: Keep everything
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	wiz, err := newConfigWizardState(cfgPath, cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate entering credentials while both routers still use keychain:.
	for i, user := range []string{"mon0", "mon1"} {
		wiz.beginEditRouter(i)
		wiz.routerForm.username = user
		wiz.routerForm.password = "pw-" + user
		if err := wiz.commitRouterForm(); err != nil {
			t.Fatal(err)
		}
	}
	if len(wiz.pendingCreds) != 2 {
		t.Fatalf("expected 2 pending keychain creds, got %d: %+v", len(wiz.pendingCreds), wiz.pendingCreds)
	}

	// Simulate failing save because keychain backend is absent on headless Linux.
	wiz.saveCred = func(_ context.Context, ref string, cred roscope.Credential) error {
		if strings.HasPrefix(ref, "keychain:") {
			return roscope.ErrSourceUnavailable
		}
		return roscope.SaveCredential(context.Background(), ref, cred)
	}
	if _, _, err := wiz.saveAll(context.Background(), nil); err == nil {
		t.Fatal("expected keychain save failure on simulated headless host")
	}

	// Switch edge0-api to file: WITHOUT retyping credentials (must carry over pending cred and drop keychain: ref),
	// and switch edge1-api to file: WITH updated credentials (must also drop old keychain: ref).
	file0 := filepath.Join(dir, "edge0.cred")
	file1 := filepath.Join(dir, "edge1.cred")

	wiz.beginEditRouter(0)
	wiz.routerForm.credRef = "file:" + file0
	wiz.routerForm.username = ""
	wiz.routerForm.password = ""
	if err := wiz.commitRouterForm(); err != nil {
		t.Fatal(err)
	}

	wiz.beginEditRouter(1)
	wiz.routerForm.credRef = "file:" + file1
	wiz.routerForm.username = "mon1-new"
	wiz.routerForm.password = "pw-new"
	if err := wiz.commitRouterForm(); err != nil {
		t.Fatal(err)
	}

	if err := wiz.openReview(); err != nil {
		t.Fatal(err)
	}
	if len(wiz.pendingCreds) != 2 {
		t.Fatalf("expected exactly 2 pending file creds after switching from keychain:, got %d: %+v", len(wiz.pendingCreds), wiz.pendingCreds)
	}
	for ref := range wiz.pendingCreds {
		if strings.HasPrefix(ref, "keychain:") {
			t.Fatalf("stale keychain ref %q remained in pendingCreds after storage switch", ref)
		}
	}

	// Save must now succeed cleanly with ZERO keychain attempts and both 0600 files written.
	if _, savedCfg, err := wiz.saveAll(context.Background(), nil); err != nil {
		t.Fatalf("saveAll failed after switching to file:: %v", err)
	} else if len(savedCfg.Inputs()) != 2 {
		t.Fatalf("expected 2 saved inputs, got %d", len(savedCfg.Inputs()))
	}
	c0, err := roscope.DefaultResolveCredential(context.Background(), "file:"+file0)
	if err != nil || c0.Username != "mon0" || c0.Password != "pw-mon0" {
		t.Fatalf("carried-over file0 cred mismatch: %+v err=%v", c0, err)
	}
	c1, err := roscope.DefaultResolveCredential(context.Background(), "file:"+file1)
	if err != nil || c1.Username != "mon1-new" || c1.Password != "pw-new" {
		t.Fatalf("updated file1 cred mismatch: %+v err=%v", c1, err)
	}
}
