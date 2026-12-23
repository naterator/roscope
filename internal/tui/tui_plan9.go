//go:build plan9

package tui

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/pkg/roscope"
)

// Options mirrors the interactive TUI options on non-Plan 9 platforms.
type Options struct {
	Session         *roscope.Session
	InitialFilter   roscope.Filter
	WindowLabel     string
	Live            bool
	NoColor         bool
	ConfigPath      string
	ThemeID         string
	ColorMode       string
	Overrides       []settings.Override
	DarkBackground  *bool
	Profile         colorprofile.Profile
	MaxBuffer       int
	MetricsInterval time.Duration
	In              io.Reader
	Out             io.Writer
}

// Run reports that the interactive Bubble Tea v2 TUI is unavailable on Plan 9.
func Run(_ context.Context, _ Options) error {
	return fmt.Errorf("roscope tui is not supported on plan9; use roscope watch, history, show, stats, or replay-report")
}
