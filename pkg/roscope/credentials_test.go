package roscope_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/naterator/roscope/pkg/roscope"
)

func TestKeychainAvailabilityAndDefaultCredentialsRef(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/tool", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	noEnv := func(string) string { return "" }
	withDBus := func(k string) string {
		if k == "DBUS_SESSION_BUS_ADDRESS" {
			return "unix:path=/run/user/1000/bus"
		}
		return ""
	}

	if !roscope.KeychainAvailableWith("darwin", noEnv, found) {
		t.Error("expected keychain available on darwin when security is present")
	}
	if roscope.KeychainAvailableWith("darwin", noEnv, missing) {
		t.Error("expected keychain unavailable on darwin when security is missing")
	}
	if !roscope.KeychainAvailableWith("linux", withDBus, found) {
		t.Error("expected keychain available on desktop linux with DBUS + secret-tool")
	}
	if roscope.KeychainAvailableWith("linux", noEnv, found) {
		t.Error("expected keychain unavailable on headless linux without DBUS_SESSION_BUS_ADDRESS")
	}
	if roscope.KeychainAvailableWith("linux", withDBus, missing) {
		t.Error("expected keychain unavailable on linux without secret-tool")
	}
	if roscope.KeychainAvailableWith("windows", withDBus, found) {
		t.Error("expected keychain unavailable on windows")
	}

	if got := roscope.DefaultCredentialsRefWith("Edge0", "/etc/roscope", true); got != "keychain:roscope/edge0" {
		t.Errorf("keychain default = %q, want keychain:roscope/edge0", got)
	}
	wantFile := "file:" + filepath.Join("/etc/roscope", "edge0.cred")
	if got := roscope.DefaultCredentialsRefWith("Edge0", "/etc/roscope", false); got != wantFile {
		t.Errorf("file default = %q, want %q", got, wantFile)
	}
	if got := roscope.DefaultCredentialsRefWith("", "", false); got != "file:~/.config/roscope/router.cred" {
		t.Errorf("empty fallback default = %q", got)
	}
}
