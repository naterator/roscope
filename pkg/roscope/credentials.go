package roscope

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrAuthFailed indicates a RouterOS endpoint rejected credentials; callers must
// halt reconnect loops rather than flooding the router with failed login attempts.
var ErrAuthFailed = errors.New("authentication failed")

// Credential holds a username/password pair resolved from a credentials_ref.
type Credential struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// CredentialResolver resolves a credentials_ref string (keychain:, env:, file:) into credentials.
type CredentialResolver func(ctx context.Context, ref string) (Credential, error)

// CredentialSaver persists a username/password pair to a keychain: or file: credentials_ref.
type CredentialSaver func(ctx context.Context, ref string, cred Credential) error

// KeychainAvailable reports whether the OS desktop keyring backend (`security`
// on macOS, or Freedesktop Secret Service via `secret-tool` with an active
// D-Bus session on Linux) is usable in the current environment.
func KeychainAvailable() bool {
	return KeychainAvailableWith(runtime.GOOS, os.Getenv, exec.LookPath)
}

// KeychainAvailableWith is the injectable implementation of KeychainAvailable.
func KeychainAvailableWith(goos string, getenv func(string) string, lookPath func(string) (string, error)) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	switch goos {
	case "darwin":
		_, err := lookPath("security")
		return err == nil
	case "linux":
		if strings.TrimSpace(getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return false
		}
		_, err := lookPath("secret-tool")
		return err == nil
	default:
		return false
	}
}

// DefaultCredentialsRef returns the recommended credentials_ref for a router on
// the current host: `keychain:roscope/<router>` when an OS desktop keyring is
// available, or a private `0600` file reference (`file:<configDir>/<router>.cred`
// or `file:~/.config/roscope/<router>.cred`) on headless servers and platforms
// without a keyring backend.
func DefaultCredentialsRef(router, configDir string) string {
	return DefaultCredentialsRefWith(router, configDir, KeychainAvailable())
}

// DefaultCredentialsRefWith builds a default credentials_ref given keyring availability.
func DefaultCredentialsRefWith(router, configDir string, keychainAvailable bool) string {
	r := strings.ToLower(strings.TrimSpace(router))
	if r == "" {
		r = "router"
	}
	if keychainAvailable {
		return "keychain:roscope/" + r
	}
	if d := strings.TrimSpace(configDir); d != "" {
		return "file:" + filepath.Join(d, r+".cred")
	}
	return "file:~/.config/roscope/" + r + ".cred"
}

// ValidateCredentialRef verifies the syntax of a credentials_ref without reading the secret.
func ValidateCredentialRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("%w: credentials_ref is required", ErrInvalidOption)
	}
	switch {
	case strings.HasPrefix(ref, "keychain:"):
		rest := strings.TrimPrefix(ref, "keychain:")
		svc, acct, ok := strings.Cut(rest, "/")
		if !ok || strings.TrimSpace(svc) == "" || strings.TrimSpace(acct) == "" {
			return fmt.Errorf("%w: keychain credentials_ref must use keychain:<service>/<account>", ErrInvalidOption)
		}
		if strings.ContainsAny(svc+acct, "\r\n\"'\\") {
			return fmt.Errorf("%w: keychain service/account cannot contain quotes or control characters", ErrInvalidOption)
		}
		return nil
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimSpace(strings.TrimPrefix(ref, "env:"))
		if name == "" || strings.ContainsAny(name, " \t\r\n=") {
			return fmt.Errorf("%w: env credentials_ref must use env:<VAR_NAME>", ErrInvalidOption)
		}
		return nil
	case strings.HasPrefix(ref, "file:"):
		p := strings.TrimSpace(strings.TrimPrefix(ref, "file:"))
		if p == "" {
			return fmt.Errorf("%w: file credentials_ref must use file:<path>", ErrInvalidOption)
		}
		return nil
	default:
		return fmt.Errorf("%w: credentials_ref must start with keychain:, env:, or file: (plaintext secrets are not allowed)", ErrInvalidOption)
	}
}

// DefaultResolveCredential resolves keychain:, env:, or file: credential references.
func DefaultResolveCredential(ctx context.Context, ref string) (Credential, error) {
	return ResolveCredentialWithEnv(ctx, ref, os.Getenv)
}

// ResolveCredentialWithEnv resolves a credentials_ref using the provided environment lookup.
func ResolveCredentialWithEnv(ctx context.Context, ref string, getenv func(string) string) (Credential, error) {
	if err := ValidateCredentialRef(ref); err != nil {
		return Credential{}, err
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	ref = strings.TrimSpace(ref)
	switch {
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimSpace(strings.TrimPrefix(ref, "env:"))
		val := getenv(name)
		if val == "" {
			return Credential{}, fmt.Errorf("%w: environment variable %s is empty or unset", ErrSourceUnavailable, name)
		}
		return parseCredentialPair(val, "env:"+name)

	case strings.HasPrefix(ref, "file:"):
		rawPath := strings.TrimSpace(strings.TrimPrefix(ref, "file:"))
		path, err := expandHomePath(rawPath, getenv)
		if err != nil {
			return Credential{}, err
		}
		fi, err := os.Stat(path)
		if err != nil {
			return Credential{}, fmt.Errorf("%w: credential file %s: %v", ErrSourceUnavailable, path, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			return Credential{}, fmt.Errorf("%w: credential file %s must have private permissions (0600), got %04o", ErrInvalidOption, path, fi.Mode().Perm())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return Credential{}, fmt.Errorf("%w: read credential file %s: %v", ErrSourceUnavailable, path, err)
		}
		return parseCredentialFile(string(data), path)

	case strings.HasPrefix(ref, "keychain:"):
		rest := strings.TrimPrefix(ref, "keychain:")
		svc, acct, _ := strings.Cut(rest, "/")
		return lookupKeychainCredential(ctx, svc, acct)
	}
	return Credential{}, fmt.Errorf("%w: unsupported credentials_ref scheme", ErrInvalidOption)
}

// SaveCredential persists credentials to a keychain: or file: credentials_ref.
func SaveCredential(ctx context.Context, ref string, cred Credential) error {
	return SaveCredentialWithEnv(ctx, ref, cred, os.Getenv)
}

// SaveCredentialWithEnv persists credentials using the provided environment lookup.
func SaveCredentialWithEnv(ctx context.Context, ref string, cred Credential, getenv func(string) string) error {
	if err := ValidateCredentialRef(ref); err != nil {
		return err
	}
	if strings.TrimSpace(cred.Username) == "" {
		return fmt.Errorf("%w: credential username cannot be empty", ErrInvalidOption)
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	ref = strings.TrimSpace(ref)
	switch {
	case strings.HasPrefix(ref, "keychain:"):
		rest := strings.TrimPrefix(ref, "keychain:")
		svc, acct, _ := strings.Cut(rest, "/")
		return saveKeychainCredential(ctx, strings.TrimSpace(svc), strings.TrimSpace(acct), cred)

	case strings.HasPrefix(ref, "file:"):
		rawPath := strings.TrimSpace(strings.TrimPrefix(ref, "file:"))
		path, err := expandHomePath(rawPath, getenv)
		if err != nil {
			return err
		}
		return saveCredentialFile(path, cred)

	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimSpace(strings.TrimPrefix(ref, "env:"))
		return fmt.Errorf("%w: env:%s is read from your shell environment; run export %s='user:pass' instead", ErrInvalidOption, name, name)
	}
	return fmt.Errorf("%w: unsupported credentials_ref scheme", ErrInvalidOption)
}

func saveCredentialFile(path string, cred Credential) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".roscope-cred-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	content := fmt.Sprintf("username=%s\npassword=%s\n", cred.Username, cred.Password)
	n, err := io.WriteString(tmp, content)
	if err == nil && n != len(content) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func saveKeychainCredential(ctx context.Context, service, account string, cred Credential) error {
	payload, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		// Use `security -i` with -X <hex> on stdin so the password never appears in process argv.
		hexPayload := hex.EncodeToString(payload)
		label := fmt.Sprintf("ROScope (%s/%s)", service, account)
		script := fmt.Sprintf("add-generic-password -U -s %q -a %q -l %q -X %s\n", service, account, label, hexPayload)
		cmd := exec.CommandContext(ctx, "security", "-i")
		cmd.Stdin = strings.NewReader(script)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return fmt.Errorf("%w: macOS Keychain store failed for %s/%s: %s", ErrSourceUnavailable, service, account, msg)
			}
			return fmt.Errorf("%w: macOS Keychain store failed for %s/%s: %v", ErrSourceUnavailable, service, account, err)
		}
		return nil
	case "linux":
		if _, lpErr := exec.LookPath("secret-tool"); lpErr != nil {
			return fmt.Errorf("%w: Linux desktop keyring (secret-tool / Freedesktop Secret Service) is not installed; on headless Linux use file:~/.config/roscope/%s.cred (0600) or env:<VAR>", ErrSourceUnavailable, account)
		}
		if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return fmt.Errorf("%w: no D-Bus desktop session for secret-tool (Freedesktop Secret Service); on headless Linux use file:~/.config/roscope/%s.cred (0600) or env:<VAR>", ErrSourceUnavailable, account)
		}
		label := fmt.Sprintf("ROScope (%s/%s)", service, account)
		cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label="+label, "service", service, "account", account)
		cmd.Stdin = bytes.NewReader(payload)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return fmt.Errorf("%w: secret-tool store failed for %s/%s: %s (on headless Linux use file: or env:)", ErrSourceUnavailable, service, account, msg)
			}
			return fmt.Errorf("%w: secret-tool store failed for %s/%s: %v (on headless Linux use file: or env:)", ErrSourceUnavailable, service, account, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: keychain credential storage is not supported on %s; use file: or env:", ErrSourceUnavailable, runtime.GOOS)
	}
}

func parseCredentialPair(raw, source string) (Credential, error) {
	user, pass, ok := strings.Cut(strings.TrimRight(raw, "\r\n"), ":")
	if !ok || strings.TrimSpace(user) == "" {
		return Credential{}, fmt.Errorf("%w: credential from %s must use username:password format", ErrInvalidOption, source)
	}
	return Credential{Username: user, Password: pass}, nil
}

func parseCredentialFile(content, path string) (Credential, error) {
	var user, pass string
	var sawKV bool
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "user", "username":
				user = strings.TrimSpace(v)
				sawKV = true
				continue
			case "pass", "password":
				pass = strings.TrimSpace(v)
				sawKV = true
				continue
			}
		}
		if !sawKV {
			return parseCredentialPair(line, path)
		}
	}
	if err := scanner.Err(); err != nil {
		return Credential{}, err
	}
	if sawKV && user != "" {
		return Credential{Username: user, Password: pass}, nil
	}
	return Credential{}, fmt.Errorf("%w: credential file %s did not contain username/password", ErrInvalidOption, path)
}

func decodeKeychainSecret(account, raw string) Credential {
	secret := strings.TrimRight(raw, "\r\n")
	if strings.HasPrefix(secret, "{") {
		var parsed Credential
		if err := json.Unmarshal([]byte(secret), &parsed); err == nil && parsed.Username != "" {
			return parsed
		}
	}
	if u, p, ok := strings.Cut(secret, ":"); ok && u != "" && !strings.Contains(account, "@") && u == account {
		return Credential{Username: u, Password: p}
	}
	return Credential{Username: account, Password: secret}
}

func lookupKeychainCredential(ctx context.Context, service, account string) (Credential, error) {
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.CommandContext(ctx, "security", "find-generic-password", "-s", service, "-a", account, "-w")
		out, err := cmd.Output()
		if err != nil {
			return Credential{}, fmt.Errorf("%w: macOS Keychain lookup failed for %s/%s: %v", ErrSourceUnavailable, service, account, err)
		}
		return decodeKeychainSecret(account, string(out)), nil
	case "linux":
		if _, lpErr := exec.LookPath("secret-tool"); lpErr != nil {
			return Credential{}, fmt.Errorf("%w: Linux desktop keyring (secret-tool / Freedesktop Secret Service) is not installed; use file: or env:", ErrSourceUnavailable)
		}
		cmd := exec.CommandContext(ctx, "secret-tool", "lookup", "service", service, "account", account)
		out, err := cmd.Output()
		if err != nil {
			return Credential{}, fmt.Errorf("%w: secret-tool lookup failed for %s/%s: %v (on headless Linux use file: or env:)", ErrSourceUnavailable, service, account, err)
		}
		return decodeKeychainSecret(account, string(out)), nil
	default:
		return Credential{}, fmt.Errorf("%w: keychain credentials_ref is not supported on %s; use env: or file:", ErrSourceUnavailable, runtime.GOOS)
	}
}

func expandHomePath(p string, getenv func(string) string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home := ""
		if getenv != nil {
			home = getenv("HOME")
		}
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("%w: expand %q: %v", ErrInvalidOption, p, err)
			}
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~/")), nil
	}
	return p, nil
}
