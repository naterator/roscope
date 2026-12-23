//go:build plan9

package tui

import (
	"context"
	"io"

	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/pkg/roscope"
)

// SetupOptions mirrors the interactive Setup TUI options on non-Plan 9 platforms.
type SetupOptions struct {
	ConfigPath   string
	PreselectAPI bool
	ThemeID      string
	ColorMode    string
	Profile      colorprofile.Profile
	HomeDir      string
	In           io.Reader
	Out          io.Writer
}

// PendingCredential holds a RouterOS login entered during setup to be saved
// to Keychain or a private file upon final confirmation.
type PendingCredential struct {
	Ref  string
	Cred roscope.Credential
}

// SetupResult reports what the setup TUI produced.
type SetupResult struct {
	Saved       bool
	SwitchToCLI bool
	Canceled    bool
	YAML        []byte
	Setup       roscope.Setup
	Credentials []PendingCredential
}

// RunSetup falls back to the CLI setup prompts on Plan 9.
func RunSetup(_ context.Context, _ SetupOptions) (SetupResult, error) {
	return SetupResult{SwitchToCLI: true}, nil
}

// RunConfigWizard reports that the interactive wizard editor is unavailable on Plan 9.
func RunConfigWizard(_ SetupOptions) (bool, error) {
	return false, nil
}
