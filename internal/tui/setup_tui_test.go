//go:build !plan9

package tui

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

func makeSetupTestCert(t *testing.T, dir, name string) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(42),
		Subject:               pkix.Name{CommonName: "roscope-setup-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSetupTUIAPIFlowWithCertTildeAndLiveThemePreview(t *testing.T) {
	home := t.TempDir()
	certsDir := filepath.Join(home, "my certs")
	if err := os.MkdirAll(certsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeSetupTestCert(t, certsDir, "router-ca.pem")

	m := NewSetupModel(SetupOptions{
		ConfigPath: filepath.Join(home, ".config", "roscope", "config.yaml"),
		HomeDir:    home,
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})

	// Step 1: mode selection (default index 0 = Direct RouterOS API-SSL).
	if m.StepName() != "mode" {
		t.Fatalf("expected mode step, got %s", m.StepName())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.StepName() != "api" {
		t.Fatalf("expected api step, got %s", m.StepName())
	}

	// Focus starts at API-SSL Address (field 2). Paste bare hostname -> :8729 auto-added on submit!
	m.Update(tea.PasteMsg{Content: "edge0.example.net"})
	// Tab to Credentials Ref (field 3), keep host-appropriate default ref,
	// Tab to RouterOS User (field 4) and RouterOS Pass (field 5), then TLS Cert (field 6).
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.PasteMsg{Content: "roscope-ro"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.PasteMsg{Content: "s3cr3t:pass!"})
	// Verify rendered form masks the password and never prints it in plaintext.
	frameWithPass := m.Render()
	if strings.Contains(frameWithPass, "s3cr3t:pass!") || !strings.Contains(frameWithPass, "••••••••••••") {
		t.Fatalf("password must be masked in setup TUI frame:\n%s", frameWithPass)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})

	// First try a bad cert path -> must show inline error WITHOUT aborting or losing fields!
	m.Update(tea.PasteMsg{Content: "~/does-not-exist.pem"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.apiForm.certErr == "" || m.StepName() != "api" {
		t.Fatalf("expected inline cert error staying on api step, got err=%q step=%s", m.apiForm.certErr, m.StepName())
	}
	// Clear bad path and enter a macOS dragged/quoted tilde path with space.
	m.apiForm.certPath = ""
	m.Update(tea.PasteMsg{Content: `'~/my certs/router-ca.pem'`})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.apiForm.certErr != "" || !strings.Contains(m.apiForm.certSummary, "roscope-setup-test-ca") {
		t.Fatalf("expected valid cert import, got err=%q summary=%q", m.apiForm.certErr, m.apiForm.certSummary)
	}

	// Jump to [Add & Continue ->] (field 10) and press Enter.
	m.focus = 10
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.StepName() != "prefs" {
		t.Fatalf("expected prefs step, got %s (err=%q)", m.StepName(), m.errText)
	}

	// Toggle tui.default (field 2) and cycle theme (field 3) -> live preview updates theme!
	m.focus = 2
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m.focus = 3
	origTheme := m.theme.SchemeID
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.theme.SchemeID == origTheme {
		t.Fatalf("expected live theme preview to change scheme from %q", origTheme)
	}

	// Advance to Review & Save (field 4) -> Enter -> Save with Enter!
	m.focus = 4
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.StepName() != "review" {
		t.Fatalf("expected review step, got %s (err=%q)", m.StepName(), m.errText)
	}
	// Use a wide frame so long t.TempDir() file: credential paths on Linux/Windows do not clip.
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	// Review frame must show credential destination + username, NEVER the password!
	wantCredRef := roscope.DefaultCredentialsRef("router1", filepath.Join(home, ".config", "roscope"))
	reviewFrame := ansi.Strip(m.Render())
	if !strings.Contains(reviewFrame, wantCredRef+" (user: roscope-ro)") || strings.Contains(reviewFrame, "s3cr3t:pass!") {
		t.Fatalf("unexpected review frame (want %q):\n%s", wantCredRef, reviewFrame)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	res := m.Result()
	if !res.Saved || len(res.YAML) == 0 {
		t.Fatalf("expected Saved=true with YAML, got %+v", res)
	}
	if strings.Contains(string(res.YAML), "s3cr3t:pass!") {
		t.Fatalf("plaintext password leaked into generated YAML")
	}
	if len(res.Credentials) != 1 || res.Credentials[0].Ref != wantCredRef || res.Credentials[0].Cred.Username != "roscope-ro" || res.Credentials[0].Cred.Password != "s3cr3t:pass!" {
		t.Fatalf("unexpected pending credentials: %+v (want ref %q)", res.Credentials, wantCredRef)
	}

	cfg, err := roscope.ParseConfig(res.YAML)
	if err != nil {
		t.Fatalf("generated YAML failed ParseConfig: %v\n%s", err, res.YAML)
	}
	if len(cfg.Inputs()) != 1 || cfg.Inputs()[0].Address != "edge0.example.net:8729" || cfg.Inputs()[0].TLSCertB64 == "" {
		t.Fatalf("unexpected generated inputs: %+v", cfg.Inputs())
	}
}

func TestSetupTUISwitchToCLIAndGeometry(t *testing.T) {
	m := NewSetupModel(SetupOptions{ConfigPath: "/tmp/roscope/config.yaml", ColorMode: "never"})
	// Verify cell widths across 40x12, 80x24, 120x40 on mode, api, files, prefs steps.
	for _, sz := range [][2]int{{40, 12}, {80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		for _, step := range []setupStep{setupStepMode, setupStepAPI, setupStepFiles, setupStepPrefs} {
			m.step = step
			frame := m.Render()
			rows := strings.Split(frame, "\n")
			if len(rows) != sz[1] {
				t.Fatalf("step %d %dx%d: height=%d", step, sz[0], sz[1], len(rows))
			}
			for i, r := range rows {
				if cw := ansi.StringWidth(r); cw != sz[0] {
					t.Errorf("step %d %dx%d row %d width=%d want %d", step, sz[0], sz[1], i, cw, sz[0])
				}
			}
		}
	}

	// Pressing 'c' on mode step hands off cleanly to CLI prompts.
	m.step = setupStepMode
	m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	if !m.Result().SwitchToCLI {
		t.Fatalf("expected SwitchToCLI=true on 'c'")
	}
}
