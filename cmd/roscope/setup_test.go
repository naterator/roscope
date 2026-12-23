package roscopecmd_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	roscopecmd "github.com/naterator/roscope/cmd/roscope"
	"github.com/naterator/roscope/pkg/roscope"
)

func TestFirstRunWizard(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "roscope", "config.yaml")
	answers := strings.Join([]string{root, "lab", "edge.log", "edge", "edge.example", "192.0.2.1", "n", "n", "n", "y", "y", "y", ""}, "\n")
	var envPath string
	run := func(input string, tty bool, args ...string) (int, string, string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := roscopecmd.Run(context.Background(), args, roscopecmd.Deps{
			In: strings.NewReader(input), Out: &out, Err: &diag,
			IsInTTY: func() bool { return tty }, IsOutTTY: func() bool { return tty },
			Env: func(k string) string {
				if k == "XDG_CONFIG_HOME" {
					return root
				}
				if k == "ROSCOPE_CONFIG" {
					return envPath
				}
				return ""
			},
		})
		return code, out.String(), diag.String()
	}
	if code, out, diag := run(answers, false, "history", "--json"); code != 2 || out != "" || !strings.Contains(diag, "roscope setup") {
		t.Fatalf("noninteractive: %d %q %q", code, out, diag)
	}
	if code, _, diag := run(answers, true, "history", "--config", path); code != 2 || strings.Contains(diag, "Log directory") {
		t.Fatalf("missing explicit path: %d %q", code, diag)
	}
	if code, _, _ := run(strings.TrimSuffix(answers, "y\n")+"n\n", true, "setup"); code == 0 {
		t.Fatal("cancellation succeeded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("wrote config without confirmation")
	}
	if code, out, diag := run(answers, true); code != 0 || out != "" || !strings.Contains(diag, "Saved") {
		t.Fatalf("first run: %d %q %q", code, out, diag)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Fatalf("file mode %v", fi.Mode())
	}
	if code, _, diag := run(answers, true, "setup"); code != 2 || !strings.Contains(diag, "overwrite") {
		t.Fatalf("overwrite: %d %q", code, diag)
	}
	if code, _, diag := run("", false, "check-config"); code != 0 {
		t.Fatal(diag)
	}
	log := "2026-12-20T00:00:01Z source=192.0.2.1 host=edge.example tag=system,info online\n"
	if err := os.WriteFile(filepath.Join(root, "edge.log"), []byte(log+log+"bad line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, diag := run("", false, "history", "--json"); code != 0 || !strings.Contains(out, "online ×2") || !strings.Contains(out, `"rule_id": "integrity"`) {
		t.Fatalf("wizard policy: %d %q %q", code, out, diag)
	}
	envPath = filepath.Join(root, "other.yaml")
	if code, _, _ := run("", false, "check-config"); code != 2 {
		t.Fatal("fell back from missing env path")
	}
	if code, _, diag := run("", false, "check-config", "--config", path); code != 0 {
		t.Fatal(diag)
	}
	if code, _, diag := run(strings.Replace(answers, "y\ny\ny\n", "n\nn\ny\n", 1), true, "setup"); code != 0 {
		t.Fatal(diag)
	}
	data, err := os.ReadFile(envPath)
	if err != nil || bytes.Contains(data, []byte("id: integrity")) || bytes.Contains(data, []byte("id: repeats")) || bytes.Contains(data, []byte("alpha")) {
		t.Fatalf("unexpected starter rules: %s %v", data, err)
	}
	if _, err := roscope.LoadConfig(envPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, []byte("invalid: yes"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, diag := run(answers, true, "history"); code != 2 || out != "" || !strings.Contains(diag, "invalid") {
		t.Fatalf("invalid config: %d %q %q", code, out, diag)
	}
}

func TestSetupAllowsEmptyOrNoneLogDirectoryForAPIOnly(t *testing.T) {
	for _, logDirInput := range []string{"", "none"} {
		t.Run("logdir="+logDirInput, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "roscope", "config.yaml")
			answers := strings.Join([]string{
				logDirInput,
				"alpha",
				"edge0",
				"edge0.example.net:8729",
				"keychain:roscope/edge0",
				"n", // skip storing credentials now
				"",  // optional cert
				"n", // another API endpoint?
				"y", // flag integrity?
				"y", // group repeats?
				"y", // save?
				"",
			}, "\n")
			var out, diag bytes.Buffer
			code := roscopecmd.Run(context.Background(), []string{"setup"}, roscopecmd.Deps{
				In:       strings.NewReader(answers),
				Out:      &out,
				Err:      &diag,
				IsInTTY:  func() bool { return true },
				IsOutTTY: func() bool { return true },
				Env: func(k string) string {
					if k == "XDG_CONFIG_HOME" {
						return root
					}
					return ""
				},
			})
			if code != 0 {
				t.Fatalf("setup with logDir=%q failed: code=%d diag=%q", logDirInput, code, diag.String())
			}
			cfg, err := roscope.LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig failed: %v", err)
			}
			if len(cfg.Inputs()) != 1 || cfg.Inputs()[0].Type != roscope.InputRouterOSAPI {
				t.Fatalf("expected 1 routeros-api input, got %+v", cfg.Inputs())
			}
		})
	}
}

func TestSetupCLIRetriesBadCertExpandsTildeAndAutoAppendsPort(t *testing.T) {
	home := t.TempDir()
	certPath, _ := makeTempCertAndKey(t)
	// Copy cert under $HOME/my certs/ca.pem to test ~/ expansion + quoted/escaped paths.
	certDir := filepath.Join(home, "my certs")
	if err := os.MkdirAll(certDir, 0o700); err != nil {
		t.Fatal(err)
	}
	certBytes, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "ca.pem"), certBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(home, "roscope", "config.yaml")
	answers := strings.Join([]string{
		"none",                // log directory -> none (API-only)
		"",                    // site default: home
		"edge0",               // router ID
		"edge0.example.net",   // bare host -> auto-appends :8729!
		"",                    // credentials default (keychain: or file: depending on host)
		"y",                   // store credentials now
		"roscope-ro",          // RouterOS username
		"hunter2:pass",        // RouterOS password
		"~/nonexistent.pem",   // bad cert -> must retry, NOT abort!
		"~/my\\ certs/ca.pem", // escaped space + tilde -> succeeds!
		"",                    // server_name default
		"n",                   // another endpoint?
		"y",                   // flag integrity?
		"y",                   // group repeats?
		"y",                   // save?
		"",
	}, "\n")

	var savedRef string
	var savedCred roscope.Credential
	var out, diag bytes.Buffer
	code := roscopecmd.Run(context.Background(), []string{"setup", "--cli"}, roscopecmd.Deps{
		In:       strings.NewReader(answers),
		Out:      &out,
		Err:      &diag,
		IsInTTY:  func() bool { return true },
		IsOutTTY: func() bool { return true },
		SaveCredential: func(_ context.Context, ref string, cred roscope.Credential) error {
			savedRef = ref
			savedCred = cred
			return nil
		},
		Env: func(k string) string {
			switch k {
			case "HOME":
				return home
			case "XDG_CONFIG_HOME":
				return home
			}
			return ""
		},
	})
	if code != 0 {
		t.Fatalf("setup --cli failed: code=%d diag=%q", code, diag.String())
	}
	if !strings.Contains(diag.String(), "try again") || !strings.Contains(diag.String(), "Imported 1 certificate(s)") {
		t.Fatalf("expected inline cert retry + success, got:\n%s", diag.String())
	}
	wantRef := roscope.DefaultCredentialsRef("edge0", filepath.Dir(cfgPath))
	if savedRef != wantRef || savedCred.Username != "roscope-ro" || savedCred.Password != "hunter2:pass" {
		t.Fatalf("unexpected saved credential: ref=%q (want %q) cred=%+v", savedRef, wantRef, savedCred)
	}

	// Test config set-credentials against a file: ref round-trip!
	credFile := filepath.Join(home, "creds.txt")
	if err := roscope.SaveCredentialWithEnv(context.Background(), "file:"+credFile, roscope.Credential{Username: "apiuser", Password: "p:w!"}, nil); err != nil {
		t.Fatalf("SaveCredentialWithEnv(file:) failed: %v", err)
	}
	gotCred, err := roscope.ResolveCredentialWithEnv(context.Background(), "file:"+credFile, nil)
	if err != nil || gotCred.Username != "apiuser" || gotCred.Password != "p:w!" {
		t.Fatalf("ResolveCredentialWithEnv(file:) mismatch: %+v err=%v", gotCred, err)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if len(cfg.Inputs()) != 1 || cfg.Inputs()[0].Address != "edge0.example.net:8729" || cfg.Inputs()[0].TLSCertB64 == "" {
		t.Fatalf("unexpected inputs: %+v", cfg.Inputs())
	}
}
