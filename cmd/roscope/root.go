package roscopecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/tui"
	"github.com/naterator/roscope/pkg/roscope"
	"github.com/spf13/cobra"
)

// Exit codes form a stable product contract.
const (
	ExitOK                = 0
	ExitGeneralError      = 1
	ExitUsage             = 2
	ExitSourceUnavailable = 3
	ExitNotFound          = 4
	ExitInterrupted       = 130
)

// Deps supplies injectable streams, clocks, and TTY checks so every command
// invocation constructs fresh state without process-global leakage.
type Deps struct {
	In                io.Reader
	Out               io.Writer
	Err               io.Writer
	Now               func() time.Time
	IsInTTY           func() bool
	IsOutTTY          func() bool
	IsErrTTY          func() bool
	DarkBG            func() bool
	RunTUI            func(context.Context, tui.Options) error
	RunSetupTUI       func(context.Context, tui.SetupOptions) (tui.SetupResult, error)
	Env               func(string) string
	BuildInfo         *BuildInfo
	Updater           Updater
	Edit              func(context.Context, string) error
	ResolveCredential roscope.CredentialResolver
	SaveCredential    roscope.CredentialSaver
}

func (d Deps) effectiveBuildInfo() BuildInfo {
	if d.BuildInfo != nil {
		return *d.BuildInfo
	}
	return CurrentBuildInfo()
}

func defaultDeps() Deps {
	return Deps{
		In:             os.Stdin,
		Out:            os.Stdout,
		Err:            os.Stderr,
		Now:            func() time.Time { return time.Now().UTC() },
		IsInTTY:        func() bool { return term.IsTerminal(os.Stdin.Fd()) },
		IsOutTTY:       func() bool { return term.IsTerminal(os.Stdout.Fd()) },
		IsErrTTY:       func() bool { return term.IsTerminal(os.Stderr.Fd()) },
		RunTUI:         tui.Run,
		RunSetupTUI:    tui.RunSetup,
		SaveCredential: roscope.SaveCredential,
		Env:            os.Getenv,
	}
}

type commonFlags struct {
	path            string
	resolvedPath    string
	cfg             *roscope.Config
	prefs           settings.Preferences
	overrides       []settings.Override
	styler          cliStyler
	firstRunWizard  bool
	enable, disable []string
	dir             string
	site            string
	router          string
	topic           string
	severity        string
	peer            string
	search          string
	stream          string
	source          string
	input           string
	since           string
	until           string
	all             bool
	showRawKeys     bool
	noColor         bool
	colorMode       string
	themeName       string
	showVersion     bool
	maxBuffer       int
}

// Execute runs the CLI with signal-aware context and returns the process exit code.
func Execute(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	deps := defaultDeps()
	return Run(ctx, args, deps)
}

// Run executes roscope with explicit dependencies and returns an exit status.
func Run(ctx context.Context, args []string, deps Deps) int {
	if deps.In == nil {
		deps.In = os.Stdin
	}
	if deps.Out == nil {
		deps.Out = os.Stdout
	}
	if deps.Err == nil {
		deps.Err = os.Stderr
	}
	if deps.Now == nil {
		deps.Now = func() time.Time { return time.Now().UTC() }
	}
	if deps.IsInTTY == nil {
		deps.IsInTTY = func() bool { return false }
	}
	if deps.IsOutTTY == nil {
		deps.IsOutTTY = func() bool { return false }
	}
	if deps.IsErrTTY == nil {
		deps.IsErrTTY = func() bool { return false }
	}
	if deps.RunTUI == nil {
		deps.RunTUI = tui.Run
	}
	if deps.Env == nil {
		deps.Env = os.Getenv
	}

	root, cf := newRootCmdWithFlags(deps)
	root.SetArgs(args)
	root.SetIn(deps.In)
	root.SetOut(deps.Out)
	root.SetErr(deps.Err)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	// Ensure best-effort appearance styling is populated even if flag parsing failed early.
	if cf.styler.scheme.ID == "" {
		_ = cf.prepareAppearance(root, deps, false)
	}
	code := ExitCode(err)
	if code != ExitInterrupted {
		prefix := "error:"
		if cf.styler.errColor {
			prefix = cf.styler.errText(prefix)
		}
		fmt.Fprintf(deps.Err, "%s %s\n", prefix, roscope.SanitizeDisplay(err.Error()))
	}
	return code
}

// ExitCode translates a domain or flag error once at the CLI boundary.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	if errors.Is(err, roscope.ErrInvalidOption) {
		return ExitUsage
	}
	if errors.Is(err, roscope.ErrSourceUnavailable) {
		return ExitSourceUnavailable
	}
	if errors.Is(err, roscope.ErrNotFound) {
		return ExitNotFound
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "unknown command") ||
		strings.Contains(msg, "accepts ") ||
		strings.Contains(msg, "requires at least") ||
		strings.Contains(msg, "flag needs an argument") {
		return ExitUsage
	}
	return ExitGeneralError
}

// NewRootCmd constructs a fresh Cobra command tree with no shared global flags.
func NewRootCmd(deps Deps) *cobra.Command {
	root, _ := newRootCmdWithFlags(deps)
	return root
}

func newRootCmdWithFlags(deps Deps) (*cobra.Command, *commonFlags) {
	cf := &commonFlags{}

	root := &cobra.Command{
		Use:               "roscope",
		Short:             "Reversible RouterOS log viewer, live tail, and replay analyzer",
		Long:              "roscope streams and queries RouterOS logs from files or live RouterOS API/REST endpoints with YAML-defined rules, themes, a searchable command palette, and a Bubble Tea v2 TUI.",
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error { return cf.prepare(cmd, deps) },
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cf.showVersion {
				info := deps.effectiveBuildInfo()
				line := fmt.Sprintf("roscope %s (%s, %s)", info.Version, info.Commit, info.BuildDate)
				if cf.styler.outColor {
					line = cf.styler.outKey("roscope") + " " + cf.styler.outHeading(info.Version) + " " + cf.styler.outMuted(fmt.Sprintf("(%s, %s)", info.Commit, info.BuildDate))
				}
				_, err := fmt.Fprintln(deps.Out, line)
				return err
			}
			// First-run setup wizard completed on bare TTY invocation.
			if cf.firstRunWizard {
				return nil
			}
			// Launch TUI automatically when tui.default: true on interactive TTY.
			if cf.cfg != nil && cf.prefs.TUIDefault && deps.IsInTTY() && deps.IsOutTTY() {
				return cf.runTUI(cmd, deps, "30m")
			}
			return cmd.Help()
		},
	}

	pf := root.PersistentFlags()
	pf.StringVar(&cf.path, "config", "", "YAML configuration (or ROSCOPE_CONFIG)")
	pf.StringSliceVar(&cf.enable, "enable", nil, "enable named configuration toggles")
	pf.StringSliceVar(&cf.disable, "disable", nil, "disable named configuration toggles")
	pf.StringVar(&cf.dir, "dir", "", "override configured log directory")
	pf.StringVar(&cf.site, "site", "", "filter by site")
	pf.StringVar(&cf.router, "router", "", "filter by router ID or hostname")
	pf.StringVar(&cf.topic, "topic", "", "filter by topic substring")
	pf.StringVar(&cf.severity, "severity", "", "filter by configured severity")
	pf.StringVar(&cf.peer, "peer", "", "filter by WireGuard peer name")
	pf.StringVar(&cf.search, "search", "", "case-insensitive search text")
	pf.StringVar(&cf.stream, "stream", "", "configured log stream or all")
	pf.StringVar(&cf.source, "source", "", "filter inputs by source kind (all, file, api)")
	pf.StringVar(&cf.input, "input", "", "filter by named modular input")
	pf.BoolVar(&cf.all, "all", false, "show all raw entries without display suppression or grouping")
	pf.BoolVar(&cf.showRawKeys, "show-raw-keys", false, "disable WireGuard public key masking")
	pf.BoolVar(&cf.noColor, "no-color", false, "disable ANSI color output")
	pf.StringVar(&cf.colorMode, "color", "", "color output mode (auto, always, never)")
	pf.StringVar(&cf.themeName, "theme", "", "CLI and TUI color theme name")
	pf.IntVar(&cf.maxBuffer, "max-buffer", 50000, "maximum buffered records in memory")

	root.Flags().BoolVar(&cf.showVersion, "version", false, "print roscope version and exit")

	root.AddCommand(
		newSetupCmd(cf, deps),
		&cobra.Command{Use: "check-config", Short: "Validate the selected YAML without reading logs", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			msg := "Configuration valid"
			if cf.styler.outColor {
				msg = cf.styler.outOK(msg)
			}
			_, err := fmt.Fprintln(deps.Out, msg)
			return err
		}},
		newConfigCmd(cf, deps),
		newVersionCmd(cf, deps),
		newUpdateCmd(cf, deps),
		newTUICmd(cf, deps),
		newWatchCmd(cf, deps),
		newHistoryCmd(cf, deps),
		newShowCmd(cf, deps),
		newStatsCmd(cf, deps),
		newReplayReportCmd(cf, deps),
	)

	configureThemedHelp(root, cf, deps)
	defaultHelp := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		_ = cf.prepareAppearance(cmd, deps, false)
		defaultHelp(cmd, args)
	})

	return root, cf
}

func (cf *commonFlags) collectOverrides(cmd *cobra.Command, deps Deps, validateFlags bool) ([]settings.Override, error) {
	overrides := settings.EnvironmentOverrides(deps.Env)
	if cmd != nil && cmd.Flags().Changed("theme") {
		if validateFlags {
			if _, err := settings.ParseValue("theme", cf.themeName); err != nil {
				return nil, fmt.Errorf("%w: %v", roscope.ErrInvalidOption, err)
			}
		}
		overrides = append(overrides, settings.Override{Key: "theme", Value: cf.themeName, Source: "flag --theme"})
	}
	if cmd != nil && cmd.Flags().Changed("color") {
		if validateFlags {
			if _, err := settings.ParseValue("color", cf.colorMode); err != nil {
				return nil, fmt.Errorf("%w: %v", roscope.ErrInvalidOption, err)
			}
		}
		overrides = append(overrides, settings.Override{Key: "color", Value: cf.colorMode, Source: "flag --color"})
	}
	if cf.noColor {
		overrides = append(overrides, settings.Override{Key: "color", Value: "never", Source: "flag --no-color"})
	}
	return overrides, nil
}

func (cf *commonFlags) prepareAppearance(cmd *cobra.Command, deps Deps, validateFlags bool) error {
	path, _, err := cf.configPath(deps)
	if err == nil {
		cf.resolvedPath = path
	}
	overrides, err := cf.collectOverrides(cmd, deps, validateFlags)
	if err != nil {
		return err
	}
	cf.overrides = overrides
	snap := settings.InspectBestEffort(cf.resolvedPath, overrides)
	cf.prefs = snap.Effective
	cf.styler = newCLIStyler(cf.prefs, deps, cf.noColor)
	return nil
}

func (cf *commonFlags) buildFilter(now time.Time) (roscope.Filter, error) {
	f := roscope.Filter{
		Site:        cf.site,
		Router:      cf.router,
		Topic:       cf.topic,
		Severity:    cf.severity,
		Peer:        cf.peer,
		Search:      cf.search,
		Stream:      cf.stream,
		Source:      cf.source,
		Input:       cf.input,
		IncludeAll:  cf.all,
		Toggles:     map[string]bool{},
		ShowRawKeys: cf.showRawKeys,
	}
	if f.Stream == "" {
		f.Stream = cf.cfg.DefaultStream()
	}
	for _, k := range cf.enable {
		f.Toggles[k] = true
	}
	for _, k := range cf.disable {
		if f.Toggles[k] {
			return f, fmt.Errorf("%w: conflicting settings for %s", roscope.ErrInvalidOption, k)
		}
		f.Toggles[k] = false
	}
	if strings.TrimSpace(cf.since) != "" {
		t, err := roscope.ParseDurationSpec(cf.since, now)
		if err != nil {
			return roscope.Filter{}, err
		}
		f.Since = &t
	}
	if strings.TrimSpace(cf.until) != "" {
		t, err := roscope.ParseDurationSpec(cf.until, now)
		if err != nil {
			return roscope.Filter{}, err
		}
		f.Until = &t
	}
	if err := cf.cfg.Validate(f); err != nil {
		return roscope.Filter{}, err
	}
	return f, nil
}

func (cf *commonFlags) useColor(deps Deps) bool {
	return cf.styler.outColor
}

func (cf *commonFlags) runTUI(cmd *cobra.Command, deps Deps, since string) error {
	cf.since = since
	f, err := cf.buildFilter(deps.Now())
	if err != nil {
		return err
	}
	if !deps.IsInTTY() || !deps.IsOutTTY() {
		return &roscope.Error{
			Op:      "tui",
			Code:    "tty_required",
			Message: "interactive terminal required on stdin and stdout for roscope tui (use roscope watch or roscope history in pipes)",
			Cause:   roscope.ErrInvalidOption,
		}
	}
	sess, err := roscope.Open(cmd.Context(), roscope.Options{
		Config:            cf.cfg,
		LogDir:            cf.dir,
		MaxBuffer:         cf.maxBuffer,
		Now:               deps.Now,
		ResolveCredential: deps.ResolveCredential,
	})
	if err != nil {
		return err
	}
	defer sess.Close()
	colorMode := cf.prefs.Color
	if cf.noColor {
		colorMode = "never"
	}
	var darkPtr *bool
	if deps.DarkBG != nil {
		b := deps.DarkBG()
		darkPtr = &b
	}
	return deps.RunTUI(cmd.Context(), tui.Options{
		Session:         sess,
		InitialFilter:   f,
		WindowLabel:     since,
		Live:            true,
		NoColor:         !cf.useColor(deps),
		ConfigPath:      cf.resolvedPath,
		ThemeID:         cf.prefs.Theme,
		ColorMode:       colorMode,
		Overrides:       cf.overrides,
		DarkBackground:  darkPtr,
		Profile:         cf.styler.outProf,
		MaxBuffer:       cf.maxBuffer,
		MetricsInterval: tuiMetricsInterval(cf.prefs.MetricsInterval, cf.cfg),
		In:              deps.In,
		Out:             deps.Out,
	})
}

// tuiMetricsInterval resolves the live Graphs telemetry poll cadence from the
// effective UI preference, falling back to the YAML policy when unset. "off"
// returns a negative sentinel so NewModel distinguishes an explicit override
// from an omitted option.
func tuiMetricsInterval(pref string, cfg *roscope.Config) time.Duration {
	text := strings.TrimSpace(pref)
	if text == "" {
		if cfg != nil {
			d := cfg.MetricsInterval()
			if d <= 0 {
				return -1
			}
			return d
		}
		return roscope.DefaultMetricsInterval
	}
	if strings.EqualFold(text, "off") {
		return -1
	}
	if d, err := time.ParseDuration(text); err == nil && d > 0 {
		return d
	}
	if cfg != nil {
		d := cfg.MetricsInterval()
		if d <= 0 {
			return -1
		}
		return d
	}
	return roscope.DefaultMetricsInterval
}

func newTUICmd(cf *commonFlags, deps Deps) *cobra.Command {
	since := "30m"
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive live Bubble Tea v2 viewer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cf.runTUI(cmd, deps, since)
		},
	}
	cmd.Flags().StringVar(&since, "since", "30m", "initial history lookback window (e.g. 30m, 2h, 1d)")
	return cmd
}

func newWatchCmd(cf *commonFlags, deps Deps) *cobra.Command {
	since := "now"
	var asJSONL bool
	var pollInterval time.Duration
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Follow live router events across log rotations or live RouterOS endpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cf.since = since
			f, err := cf.buildFilter(deps.Now())
			if err != nil {
				return err
			}
			sess, err := roscope.Open(cmd.Context(), roscope.Options{
				Config:            cf.cfg,
				LogDir:            cf.dir,
				MaxBuffer:         cf.maxBuffer,
				PollInterval:      pollInterval,
				Now:               deps.Now,
				ResolveCredential: deps.ResolveCredential,
			})
			if err != nil {
				return err
			}
			defer sess.Close()

			useColor := cf.useColor(deps) && !asJSONL
			startAtEnd := strings.EqualFold(strings.TrimSpace(since), "now")

			// If a historical lookback was requested (not "now"), emit backlog first.
			if !startAtEnd {
				res, err := sess.History(cmd.Context(), f)
				if err != nil {
					return err
				}
				writeDiagnostics(deps.Err, res.Diagnostics, cf.styler)
				if asJSONL {
					if err := writeRowsJSONL(deps.Out, res.Rows); err != nil {
						return err
					}
				} else {
					if err := writeRowsHuman(deps.Out, res.Rows, useColor, cf.styler); err != nil {
						return err
					}
				}
				startAtEnd = true
			}

			ch, err := sess.Watch(cmd.Context(), f, startAtEnd)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(deps.Out)
			for ev := range ch {
				if ev.Diagnostic != nil {
					writeDiagnostics(deps.Err, []roscope.SourceDiagnostic{*ev.Diagnostic}, cf.styler)
				}
				if ev.Row == nil {
					continue
				}
				if asJSONL {
					if err := enc.Encode(ev.Row); err != nil {
						return err
					}
				} else {
					if err := writeSingleRowHuman(deps.Out, *ev.Row, useColor, cf.styler); err != nil {
						return err
					}
				}
			}
			if cmd.Context().Err() != nil {
				return cmd.Context().Err()
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "now", "start point (now, 30m, 2h, RFC3339)")
	cmd.Flags().BoolVar(&asJSONL, "jsonl", false, "emit newline-delimited JSON records")
	cmd.Flags().DurationVar(&pollInterval, "poll", 250*time.Millisecond, "file poll interval")
	return cmd
}

func newHistoryCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var since, until, fieldsSpec string
	var asJSON, asJSONL, noHeader bool
	cmd := &cobra.Command{
		Use:   "history",
		Short: "Query merged current and rotated router log history",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			modeCount := 0
			if asJSON {
				modeCount++
			}
			if asJSONL {
				modeCount++
			}
			if fieldsSpec != "" {
				modeCount++
			}
			if modeCount > 1 {
				return &roscope.Error{
					Op:      "history",
					Code:    "output_conflict",
					Message: "--json, --jsonl, and --fields are mutually exclusive",
					Cause:   roscope.ErrInvalidOption,
				}
			}
			if noHeader && fieldsSpec == "" {
				return &roscope.Error{
					Op:      "history",
					Code:    "invalid_no_header",
					Message: "--no-header is only valid with --fields",
					Cause:   roscope.ErrInvalidOption,
				}
			}
			fields, err := validateFields(fieldsSpec)
			if err != nil {
				return err
			}

			cf.since = since
			cf.until = until
			f, err := cf.buildFilter(deps.Now())
			if err != nil {
				return err
			}

			sess, err := roscope.Open(cmd.Context(), roscope.Options{
				Config:            cf.cfg,
				LogDir:            cf.dir,
				MaxBuffer:         cf.maxBuffer,
				Now:               deps.Now,
				ResolveCredential: deps.ResolveCredential,
			})
			if err != nil {
				return err
			}
			defer sess.Close()

			res, err := sess.History(cmd.Context(), f)
			if err != nil {
				return err
			}
			writeDiagnostics(deps.Err, res.Diagnostics, cf.styler)

			switch {
			case asJSON:
				return writeRowsJSON(deps.Out, res.Rows)
			case asJSONL:
				return writeRowsJSONL(deps.Out, res.Rows)
			case len(fields) > 0:
				return writeRowsFields(deps.Out, res.Rows, fields, noHeader)
			default:
				return writeRowsHuman(deps.Out, res.Rows, cf.useColor(deps), cf.styler)
			}
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "start of time window (e.g. 2h, 1d, 7d, RFC3339)")
	cmd.Flags().StringVar(&until, "until", "", "end of time window (RFC3339 or YYYY-MM-DD)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON array")
	cmd.Flags().BoolVar(&asJSONL, "jsonl", false, "emit newline-delimited JSON")
	cmd.Flags().StringVar(&fieldsSpec, "fields", "", "comma-separated TSV fields")
	cmd.Flags().BoolVar(&noHeader, "no-header", false, "omit TSV header row (requires --fields)")
	return cmd
}

func newShowCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var since, until string
	var contextLines int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Inspect one row by ID along with its matched rule and nearby raw context",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cf.since = since
			cf.until = until
			f, err := cf.buildFilter(deps.Now())
			if err != nil {
				return err
			}
			sess, err := roscope.Open(cmd.Context(), roscope.Options{
				Config:            cf.cfg,
				LogDir:            cf.dir,
				MaxBuffer:         cf.maxBuffer,
				Now:               deps.Now,
				ResolveCredential: deps.ResolveCredential,
			})
			if err != nil {
				return err
			}
			defer sess.Close()

			res, err := sess.History(cmd.Context(), f)
			if err != nil {
				return err
			}
			writeDiagnostics(deps.Err, res.Diagnostics, cf.styler)

			cw, err := sess.Context(cmd.Context(), args[0], contextLines, contextLines)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(deps.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(cw)
			}
			e := cw.Target.Entry
			lbl := func(s string) string {
				if cf.styler.outColor {
					return cf.styler.outMuted(fmt.Sprintf("%-13s", s))
				}
				return fmt.Sprintf("%-13s", s)
			}
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("ID:"), cw.Target.ID)
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("Timestamp:"), e.Timestamp.UTC().Format(time.RFC3339Nano))
			fmt.Fprintf(deps.Out, "%s %s (%s)\n", lbl("Router:"), e.Router, e.Site)
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("Level:"), cf.styler.level(e.Level, string(e.Level), cf.useColor(deps)))
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("Topics:"), strings.Join(e.Topics, ","))
			fmt.Fprintf(deps.Out, "%s %s (%s)\n", lbl("Rule:"), e.RuleID, e.Disposition)
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("Reason:"), e.RuleReason)
			fmt.Fprintf(deps.Out, "%s %s:%d\n", lbl("Location:"), e.Location.File, e.Location.LineNumber)
			fmt.Fprintf(deps.Out, "%s %d\n", lbl("Count:"), cw.Target.Count)
			raw := e.Display(e.RawLine, cf.showRawKeys)
			fmt.Fprintf(deps.Out, "%s %s\n", lbl("Raw:"), raw)
			if len(cw.Before) > 0 || len(cw.After) > 0 {
				heading := fmt.Sprintf("Nearby raw context (%s):", e.Router)
				if cf.styler.outColor {
					heading = cf.styler.outHeading(heading)
				}
				fmt.Fprintf(deps.Out, "\n%s\n", heading)
				for _, b := range cw.Before {
					fmt.Fprintf(deps.Out, "  - %s [%s] %s\n", b.Timestamp.UTC().Format("15:04:05"), b.RuleID, b.MaskedMessage)
				}
				fmt.Fprintf(deps.Out, "  > %s [%s] %s\n", e.Timestamp.UTC().Format("15:04:05"), e.RuleID, e.MaskedMessage)
				for _, a := range cw.After {
					fmt.Fprintf(deps.Out, "  + %s [%s] %s\n", a.Timestamp.UTC().Format("15:04:05"), a.RuleID, a.MaskedMessage)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "time window start")
	cmd.Flags().StringVar(&until, "until", "", "time window end")
	cmd.Flags().IntVar(&contextLines, "context", 3, "nearby raw lines before and after from the same router")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newStatsCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var since, until, groupSpec string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Summarize log volume by router, site, rule, topic, or level",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cf.since = since
			cf.until = until
			f, err := cf.buildFilter(deps.Now())
			if err != nil {
				return err
			}
			var groups []string
			for _, part := range strings.Split(groupSpec, ",") {
				if s := strings.TrimSpace(part); s != "" {
					groups = append(groups, s)
				}
			}
			sess, err := roscope.Open(cmd.Context(), roscope.Options{
				Config:            cf.cfg,
				LogDir:            cf.dir,
				MaxBuffer:         reportLimit(cmd, cf),
				Now:               deps.Now,
				ResolveCredential: deps.ResolveCredential,
			})
			if err != nil {
				return err
			}
			defer sess.Close()

			res, err := sess.Stats(cmd.Context(), f, groups)
			if err != nil {
				return err
			}
			writeDiagnostics(deps.Err, res.Diagnostics, cf.styler)
			if err := checkReport(res.Diagnostics); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(deps.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}
			return writeStatsHuman(deps.Out, res, cf.styler)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "start of time window (e.g. 7d)")
	cmd.Flags().StringVar(&until, "until", "", "end of time window")
	cmd.Flags().StringVar(&groupSpec, "group", "router,rule", "comma-separated dimensions (router,site,rule,disposition,topic,level)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newReplayReportCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var since, until string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "replay-report",
		Short: "Run a dry replay report showing rule counts, reduction rate, and remaining noise",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cf.since = since
			cf.until = until
			f, err := cf.buildFilter(deps.Now())
			if err != nil {
				return err
			}
			sess, err := roscope.Open(cmd.Context(), roscope.Options{
				Config:            cf.cfg,
				LogDir:            cf.dir,
				MaxBuffer:         reportLimit(cmd, cf),
				Now:               deps.Now,
				ResolveCredential: deps.ResolveCredential,
			})
			if err != nil {
				return err
			}
			defer sess.Close()

			rep, err := sess.ReplayReport(cmd.Context(), f)
			if err != nil {
				return err
			}
			writeDiagnostics(deps.Err, rep.Diagnostics, cf.styler)
			if err := checkReport(rep.Diagnostics); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(deps.Out)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			return writeReplayReportHuman(deps.Out, rep, cf.styler)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "start of replay window")
	cmd.Flags().StringVar(&until, "until", "", "end of replay window")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

// Leave enough room for a week of both sites, including diagnostic streams.
func reportLimit(cmd *cobra.Command, cf *commonFlags) int {
	if cmd.Flags().Changed("max-buffer") {
		return cf.maxBuffer
	}
	return 350000
}

func checkReport(diags []roscope.SourceDiagnostic) error {
	for _, d := range diags {
		switch d.Kind {
		case "overflow", "permission", "missing", "parse":
			return fmt.Errorf("incomplete input (%s), cannot report totals: %s", d.Kind, d.Message)
		}
	}
	return nil
}
