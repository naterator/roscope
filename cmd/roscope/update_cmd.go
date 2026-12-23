package roscopecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/naterator/roscope/internal/update"
	"github.com/naterator/roscope/pkg/roscope"
	"github.com/spf13/cobra"
)

// BuildInfo carries release metadata injected at link time by scripts/build.sh or Makefile.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
}

var (
	buildMu   sync.RWMutex
	buildInfo = BuildInfo{
		Version:   "dev",
		Commit:    "unknown",
		BuildDate: "unknown",
	}
)

// SetBuildInfo records link-time version metadata.
func SetBuildInfo(info BuildInfo) {
	buildMu.Lock()
	defer buildMu.Unlock()
	if info.Version != "" {
		buildInfo.Version = info.Version
	}
	if info.Commit != "" {
		buildInfo.Commit = info.Commit
	}
	if info.BuildDate != "" {
		buildInfo.BuildDate = info.BuildDate
	}
}

// CurrentBuildInfo returns the active build metadata.
func CurrentBuildInfo() BuildInfo {
	buildMu.RLock()
	defer buildMu.RUnlock()
	return buildInfo
}

// Updater defines the GitHub release check and self-update contract matching Notes.
type Updater interface {
	Check(ctx context.Context, currentVersion, targetVersion string) (update.CheckResult, update.Release, error)
	Install(ctx context.Context, rel update.Release) error
}

func newVersionCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print roscope version and build information",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info := deps.effectiveBuildInfo()
			if asJSON {
				enc := json.NewEncoder(deps.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			}
			line := fmt.Sprintf("roscope %s (%s, %s)", info.Version, info.Commit, info.BuildDate)
			if cf.styler.outColor {
				line = cf.styler.outKey("roscope") + " " + cf.styler.outHeading(info.Version) + " " + cf.styler.outMuted(fmt.Sprintf("(%s, %s)", info.Commit, info.BuildDate))
			}
			_, err := fmt.Fprintln(deps.Out, line)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print structured version JSON")
	return cmd
}

func newUpdateCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var check, dryRun, jsonOutput bool
	var releaseVersion string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check and install GitHub releases",
		Long:  "Check github.com/naterator/roscope for releases, verify SHA-256 checksums and GitHub release attestations, and replace the current binary atomically.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info := deps.effectiveBuildInfo()
			checkOnly := check || dryRun
			if !checkOnly && releaseVersion == "" && !update.ValidVersion(info.Version) {
				return fmt.Errorf("%w: development binary requires --version for replacement", roscope.ErrInvalidOption)
			}
			if cmd.Flags().Changed("version") && !update.ValidVersion(releaseVersion) {
				return fmt.Errorf("%w: --version must be MAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH", roscope.ErrInvalidOption)
			}
			updater := deps.Updater
			if updater == nil {
				updater = update.Client{}
			}
			result, release, err := updater.Check(cmd.Context(), info.Version, releaseVersion)
			if err != nil {
				return err
			}
			if !jsonOutput {
				if cf.styler.outColor {
					_, err = fmt.Fprintf(deps.Out, "%s %s\n%s %s\n%s %t\n",
						cf.styler.outMuted("current:"), roscope.SanitizeDisplay(result.Current),
						cf.styler.outMuted("latest:"), cf.styler.outHeading(roscope.SanitizeDisplay(result.Latest)),
						cf.styler.outMuted("available:"), result.Available,
					)
				} else {
					_, err = fmt.Fprintf(deps.Out, "current: %s\nlatest: %s\navailable: %t\n",
						roscope.SanitizeDisplay(result.Current),
						roscope.SanitizeDisplay(result.Latest),
						result.Available,
					)
				}
				if err != nil {
					return err
				}
			}
			installed := !checkOnly && result.Available
			if installed {
				if err := updater.Install(cmd.Context(), release); err != nil {
					return err
				}
			}
			if jsonOutput {
				return json.NewEncoder(deps.Out).Encode(struct {
					update.CheckResult
					Installed bool `json:"installed"`
				}{result, installed})
			}
			if installed {
				msg := "installed " + roscope.SanitizeDisplay(release.Tag)
				if cf.styler.outColor {
					msg = cf.styler.outOK(msg)
				}
				_, err = fmt.Fprintln(deps.Out, msg)
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "check without replacing binary")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "alias for --check")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print structured update status")
	cmd.Flags().StringVar(&releaseVersion, "version", "", "install one release tag")
	return cmd
}
