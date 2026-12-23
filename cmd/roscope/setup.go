package roscopecmd

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/tui"
	"github.com/naterator/roscope/pkg/roscope"
	"github.com/spf13/cobra"
)

var setupIdentifierRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func (cf *commonFlags) configPath(deps Deps) (string, bool, error) {
	path, explicit, err := settings.SelectedPath(cf.path, deps.Env)
	if err != nil {
		return "", false, fmt.Errorf("%w: %v", roscope.ErrInvalidOption, err)
	}
	return path, explicit, nil
}

func isConfigSubtree(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "config" {
			return true
		}
	}
	return false
}

func skipsPolicyLoad(cmd *cobra.Command) bool {
	if isConfigSubtree(cmd) {
		return true
	}
	switch cmd.Name() {
	case "setup", "version", "update", "help", "completion", "__complete", "__completeNoDesc":
		return true
	}
	return false
}

func (cf *commonFlags) prepare(cmd *cobra.Command, deps Deps) error {
	// Stage 1: Best-effort appearance resolution (never blocks on missing/broken network policy).
	if err := cf.prepareAppearance(cmd, deps, true); err != nil {
		return err
	}

	// Stage 2: Commands that never require a network policy.
	if skipsPolicyLoad(cmd) {
		return nil
	}

	// Bare root command handling.
	if cmd.Parent() == nil {
		if cf.showVersion {
			return nil
		}
		if !deps.IsInTTY() || !deps.IsOutTTY() {
			return nil
		}
		path, explicit, err := cf.configPath(deps)
		if err != nil {
			return err
		}
		_, statErr := os.Stat(path)
		if os.IsNotExist(statErr) {
			if explicit {
				return nil
			}
			if err := cf.runSetup(cmd.Context(), deps, path, false, false, false); err != nil {
				return err
			}
			cf.firstRunWizard = true
			cf.cfg, err = roscope.LoadConfig(path)
			return err
		}
		if statErr != nil {
			if !cf.prefs.TUIDefault {
				return nil
			}
			return statErr
		}
		if !cf.prefs.TUIDefault {
			return nil
		}
		cf.cfg, err = roscope.LoadConfig(path)
		return err
	}

	// Stage 3: Strict network policy loading for operational commands.
	path, explicit, err := cf.configPath(deps)
	if err != nil {
		return err
	}
	cf.cfg, err = roscope.LoadConfig(path)
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if explicit || !deps.IsInTTY() || !deps.IsOutTTY() || cmd.Name() == "check-config" {
		return fmt.Errorf("%w: no configuration at %s. Run roscope setup or use --config FILE", roscope.ErrInvalidOption, path)
	}
	if err := cf.runSetup(cmd.Context(), deps, path, false, false, false); err != nil {
		return err
	}
	cf.cfg, err = roscope.LoadConfig(path)
	return err
}

func newSetupCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var liveAPI, cliOnly, forceTUI, editExisting bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Create or edit a YAML configuration interactively (TUI by default, or --cli)",
		Long:  "Create a new ROScope YAML configuration interactively, or pass --edit to re-run the configuration wizard on an existing file (keeping comments, rules, and existing routers while adding, editing, testing, or deleting inputs).",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cliOnly && forceTUI {
				return fmt.Errorf("%w: --cli and --tui are mutually exclusive", roscope.ErrInvalidOption)
			}
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			if editExisting {
				return cf.runEditSetup(deps, path)
			}
			return cf.runSetup(cmd.Context(), deps, path, liveAPI, cliOnly, forceTUI)
		},
	}
	cmd.Flags().BoolVar(&liveAPI, "api", false, "preselect direct RouterOS API-SSL endpoints with optional certificate import")
	cmd.Flags().BoolVar(&cliOnly, "cli", false, "use plain interactive CLI prompts instead of the Setup TUI")
	cmd.Flags().BoolVar(&forceTUI, "tui", false, "launch the interactive Setup TUI")
	cmd.Flags().BoolVar(&editExisting, "edit", false, "open the re-entrant Configuration Wizard on an existing config file")
	return cmd
}

func (cf *commonFlags) runEditSetup(deps Deps, path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%w: cannot edit %s: %v", roscope.ErrInvalidOption, path, err)
	}
	if !deps.IsInTTY() || !deps.IsOutTTY() {
		return fmt.Errorf("%w: interactive terminal required for roscope setup --edit (or use 'roscope config edit')", roscope.ErrInvalidOption)
	}
	colorMode := cf.prefs.Color
	if cf.noColor {
		colorMode = "never"
	}
	saved, err := tui.RunConfigWizard(tui.SetupOptions{
		ConfigPath: path,
		ThemeID:    cf.prefs.Theme,
		ColorMode:  colorMode,
		Profile:    cf.styler.outProf,
		HomeDir:    deps.Env("HOME"),
		In:         deps.In,
		Out:        deps.Out,
	})
	if err != nil {
		return err
	}
	if !saved {
		return fmt.Errorf("%w: configuration wizard canceled, nothing written", roscope.ErrInvalidOption)
	}
	fmt.Fprintf(deps.Err, "Updated %s.\n", roscope.SanitizeDisplay(path))
	return nil
}

func (cf *commonFlags) runSetup(ctx context.Context, deps Deps, path string, liveAPI, cliOnly, forceTUI bool) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%w: refusing to overwrite %s (use 'roscope setup --edit' to modify it)", roscope.ErrInvalidOption, path)
	} else if !os.IsNotExist(err) {
		return err
	}

	if forceTUI && (!deps.IsInTTY() || !deps.IsOutTTY()) {
		return fmt.Errorf("%w: interactive terminal required for roscope setup --tui (use roscope setup --cli for line prompts)", roscope.ErrInvalidOption)
	}

	useTUI := !cliOnly && deps.IsInTTY() && deps.IsOutTTY() && (forceTUI || deps.RunSetupTUI != nil)
	if useTUI {
		runner := deps.RunSetupTUI
		if runner == nil {
			runner = tui.RunSetup
		}
		colorMode := cf.prefs.Color
		if cf.noColor {
			colorMode = "never"
		}
		res, err := runner(ctx, tui.SetupOptions{
			ConfigPath:   path,
			PreselectAPI: liveAPI,
			ThemeID:      cf.prefs.Theme,
			ColorMode:    colorMode,
			Profile:      cf.styler.outProf,
			HomeDir:      deps.Env("HOME"),
			In:           deps.In,
			Out:          deps.Out,
		})
		if err != nil {
			return err
		}
		if res.SwitchToCLI {
			return wizardCLI(ctx, deps, path, liveAPI)
		}
		if !res.Saved {
			return fmt.Errorf("%w: setup canceled, nothing written", roscope.ErrInvalidOption)
		}
		for _, pc := range res.Credentials {
			if err := savePendingCredential(ctx, deps, pc.Ref, pc.Cred); err != nil {
				return err
			}
			fmt.Fprintf(deps.Err, "Stored credentials in %s (user: %s).\n", roscope.SanitizeDisplay(pc.Ref), roscope.SanitizeDisplay(pc.Cred.Username))
		}
		if err := saveNew(path, res.YAML); err != nil {
			return err
		}
		fmt.Fprintf(deps.Err, "Saved %s. Use roscope tui to open the viewer.\n", roscope.SanitizeDisplay(path))
		return nil
	}
	return wizardCLI(ctx, deps, path, liveAPI)
}

func savePendingCredential(ctx context.Context, deps Deps, ref string, cred roscope.Credential) error {
	if deps.SaveCredential != nil {
		return deps.SaveCredential(ctx, ref, cred)
	}
	return roscope.SaveCredentialWithEnv(ctx, ref, cred, deps.Env)
}

func readHiddenPassword(deps Deps, in *bufio.Scanner, prompt string) (string, error) {
	if f, ok := deps.In.(*os.File); ok && deps.IsInTTY() && term.IsTerminal(f.Fd()) {
		if _, err := fmt.Fprint(deps.Err, prompt+" "); err != nil {
			return "", err
		}
		pw, err := term.ReadPassword(f.Fd())
		_, _ = fmt.Fprintln(deps.Err)
		if err != nil {
			return "", err
		}
		return string(pw), nil
	}
	if _, err := fmt.Fprint(deps.Err, prompt+" "); err != nil {
		return "", err
	}
	if !in.Scan() {
		if err := in.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("%w: setup canceled, nothing written", roscope.ErrInvalidOption)
	}
	return in.Text(), nil
}

func wizardCLI(ctx context.Context, deps Deps, path string, liveAPI bool) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%w: refusing to overwrite %s", roscope.ErrInvalidOption, path)
	} else if !os.IsNotExist(err) {
		return err
	}
	in := bufio.NewScanner(deps.In)
	out := deps.Err
	homeDir := deps.Env("HOME")
	var readErr error

	readLine := func(prompt string) string {
		if readErr != nil {
			return ""
		}
		if _, err := fmt.Fprint(out, prompt+" "); err != nil {
			readErr = err
			return ""
		}
		if !in.Scan() {
			readErr = in.Err()
			if readErr == nil {
				readErr = fmt.Errorf("%w: setup canceled, nothing written", roscope.ErrInvalidOption)
			}
			return ""
		}
		return strings.TrimSpace(in.Text())
	}

	askDefault := func(prompt, def string, validate func(string) (string, error)) string {
		fullPrompt := prompt
		if def != "" {
			fullPrompt = fmt.Sprintf("%s [%s]:", prompt, def)
		}
		for readErr == nil {
			ans := readLine(fullPrompt)
			if readErr != nil {
				return ""
			}
			if ans == "" {
				ans = def
			}
			if validate == nil {
				return ans
			}
			cleaned, err := validate(ans)
			if err != nil {
				fmt.Fprintf(out, "  ! %s\n", err.Error())
				continue
			}
			return cleaned
		}
		return ""
	}

	yesDefault := func(prompt string, def bool) bool {
		hint := "[y/N]"
		if def {
			hint = "[Y/n]"
		}
		for readErr == nil {
			ans := strings.ToLower(readLine(prompt + " " + hint))
			if readErr != nil {
				return false
			}
			switch ans {
			case "":
				return def
			case "y", "yes":
				return true
			case "n", "no":
				return false
			default:
				fmt.Fprintln(out, "  ! Please enter y or n (or press Enter for default).")
			}
		}
		return false
	}

	validID := func(kind string) func(string) (string, error) {
		return func(v string) (string, error) {
			v = strings.ToLower(strings.TrimSpace(v))
			if v == "" || v == "all" || !setupIdentifierRe.MatchString(v) {
				return "", fmt.Errorf("%s must be lowercase letters/digits/._- and not 'all' (e.g. home, edge-a)", kind)
			}
			return v, nil
		}
	}

	validAddr := func(v string) (string, error) {
		s := strings.TrimSpace(v)
		if s == "" {
			return "", fmt.Errorf("address is required (e.g. edge-a.example.net:8729 or 192.168.88.1)")
		}
		for _, pfx := range []string{"https://", "http://", "api-ssl://", "tls://"} {
			if strings.HasPrefix(strings.ToLower(s), pfx) {
				s = s[len(pfx):]
				break
			}
		}
		s = strings.TrimRight(s, "/")
		if _, _, err := net.SplitHostPort(s); err == nil {
			return s, nil
		}
		if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
			return "[" + s + "]:8729", nil
		}
		if !strings.Contains(s, ":") {
			return s + ":8729", nil
		}
		return "", fmt.Errorf("expected host:port (e.g. router.local:8729); port 8729 is added if omitted")
	}

	var s roscope.Setup
	var pendingCreds []tui.PendingCredential
	askAPIEndpoints := func() {
		for readErr == nil {
			idx := len(s.Inputs) + 1
			defRouter := fmt.Sprintf("router%d", idx)
			site := roscope.Site(askDefault("Site ID (lowercase)", "home", validID("Site ID")))
			rtrName := askDefault("Router ID (lowercase)", defRouter, validID("Router ID"))
			addr := askDefault("RouterOS API-SSL address (host[:8729])", "", validAddr)
			credRef := askDefault(
				"Credentials ref (file:<path>, keychain:<svc>/<acct>, or env:<VAR>)",
				roscope.DefaultCredentialsRef(rtrName, filepath.Dir(path)),
				func(v string) (string, error) {
					if err := roscope.ValidateCredentialRef(v); err != nil {
						return "", err
					}
					return strings.TrimSpace(v), nil
				},
			)
			if readErr == nil && (strings.HasPrefix(credRef, "keychain:") || strings.HasPrefix(credRef, "file:")) {
				if yesDefault("Store RouterOS login credentials in "+credRef+" now?", true) {
					user := askDefault("RouterOS username", "", func(v string) (string, error) {
						v = strings.TrimSpace(v)
						if v == "" {
							return "", fmt.Errorf("username cannot be empty")
						}
						return v, nil
					})
					if readErr == nil {
						pw, err := readHiddenPassword(deps, in, "RouterOS password (hidden):")
						if err != nil {
							readErr = err
							return
						}
						pendingCreds = append(pendingCreds, tui.PendingCredential{
							Ref:  credRef,
							Cred: roscope.Credential{Username: user, Password: pw},
						})
					}
				}
			}

			var certB64, serverName string
			for readErr == nil {
				rawCertPath := readLine("Certificate file to import (PEM/DER CA, chain, or router cert; ~/... ok) [none]:")
				if readErr != nil || rawCertPath == "" || strings.EqualFold(rawCertPath, "none") {
					break
				}
				normPath := roscope.NormalizeUserPath(rawCertPath, homeDir)
				rawCert, err := os.ReadFile(normPath)
				if err != nil {
					fmt.Fprintf(out, "  ! Cannot read %s: %v (try again, or press Enter to skip)\n", normPath, err)
					continue
				}
				b64, certs, err := roscope.ImportCertBytes(rawCert)
				if err != nil {
					fmt.Fprintf(out, "  ! %v (try again, or press Enter to skip)\n", err)
					continue
				}
				certB64 = b64
				fp := sha256.Sum256(certs[0].Raw)
				fmt.Fprintf(out, "  Imported %d certificate(s): %s (sha256: %s)\n", len(certs), certs[0].Subject.String(), hex.EncodeToString(fp[:8]))
				serverName = readLine("TLS server_name override [auto from address]:")
				break
			}

			s.Inputs = append(s.Inputs, roscope.InputSpec{
				Name:           rtrName + "-api",
				Type:           roscope.InputRouterOSAPI,
				Router:         rtrName,
				Site:           site,
				Stream:         "general",
				Address:        addr,
				TLSCertB64:     certB64,
				ServerName:     serverName,
				CredentialsRef: credRef,
				RecentEntries:  200,
				FallbackREST:   false,
			})
			if !yesDefault("Add another RouterOS API endpoint?", false) {
				break
			}
		}
	}

	if liveAPI {
		fmt.Fprintf(out, "roscope setup (--api)\nCreate %s for direct RouterOS API-SSL log streaming.\n", roscope.SanitizeDisplay(path))
		fmt.Fprintln(out, "Tip: run 'roscope setup' in a terminal for the interactive TUI wizard.")
		askAPIEndpoints()
	} else {
		fmt.Fprintf(out, "roscope setup (CLI)\nCreate %s for RouterOS log files and/or direct RouterOS API-SSL endpoints.\n", roscope.SanitizeDisplay(path))
		fmt.Fprintln(out, "Press Enter on any prompt to accept the [default]. Enter 'none' or blank for log directory to use direct API-SSL only.")
		logDirRaw := readLine("Log directory [path|none]:")
		if readErr == nil && logDirRaw != "" && !strings.EqualFold(logDirRaw, "none") {
			s.LogDir = roscope.NormalizeUserPath(logDirRaw, homeDir)
			for readErr == nil {
				site := roscope.Site(askDefault("Site ID (lowercase)", "home", validID("Site ID")))
				name := askDefault("Active log filename in that directory", "router.log", func(v string) (string, error) {
					v = strings.TrimSpace(v)
					if v == "" || filepath.Base(v) != v {
						return "", fmt.Errorf("enter an exact filename (basename) inside %s", s.LogDir)
					}
					return v, nil
				})
				s.Files = append(s.Files, roscope.FileSpec{Name: name, Site: site, Stream: "general"})
				for readErr == nil {
					rtrName := askDefault("Router ID (lowercase)", fmt.Sprintf("router%d", len(s.Routers)+1), validID("Router ID"))
					host := askDefault("Reported hostname (matches host=)", rtrName+".local", func(v string) (string, error) {
						v = strings.TrimSpace(v)
						if v == "" || strings.ContainsAny(v, " \t\r\n") {
							return "", fmt.Errorf("hostname cannot be empty or contain spaces")
						}
						return v, nil
					})
					ip := askDefault("Sender IP (matches source=)", "192.168.88.1", func(v string) (string, error) {
						v = strings.TrimSpace(v)
						if _, err := netip.ParseAddr(v); err != nil {
							return "", fmt.Errorf("enter a valid IPv4 or IPv6 address (e.g. 192.168.88.1)")
						}
						return v, nil
					})
					s.Routers = append(s.Routers, roscope.RouterSpec{Site: site, Name: rtrName, Hostname: host, SourceIP: ip})
					if !yesDefault("Add another router to this file?", false) {
						break
					}
				}
				if !yesDefault("Add another log file?", false) {
					break
				}
			}
			if readErr == nil && yesDefault("Add a live RouterOS API endpoint?", false) {
				askAPIEndpoints()
			}
		} else if readErr == nil {
			fmt.Fprintln(out, "No filesystem log directory selected; configuring direct RouterOS API-SSL endpoint(s).")
			askAPIEndpoints()
		}
	}
	if readErr != nil {
		return readErr
	}

	fmt.Fprintln(out, "All messages stay visible. Critical, error and warning topics are highlighted.")
	s.FlagIntegrity = yesDefault("Flag malformed lines, identity mismatches and clock drift over 5s?", false)
	s.GroupRepeats = yesDefault("Group identical info messages per router and minute? (--all expands them)", false)
	if readErr != nil {
		return readErr
	}
	data, err := s.YAML()
	if err != nil {
		return err
	}
	if s.LogDir != "" {
		fmt.Fprintf(out, "\n%s\n", roscope.SanitizeDisplay(s.LogDir))
	}
	for _, f := range s.Files {
		fmt.Fprintf(out, "  %s (%s)\n", roscope.SanitizeDisplay(f.Name), f.Site)
	}
	for _, inSpec := range s.Inputs {
		tlsNote := "system trust"
		if inSpec.TLSCertB64 != "" {
			tlsNote = "imported cert"
		}
		fmt.Fprintf(out, "  %s [%s] %s (%s, %s)\n", inSpec.Name, inSpec.Type, roscope.SanitizeDisplay(inSpec.Address), inSpec.Site, tlsNote)
	}
	for _, r := range s.Routers {
		if r.Hostname != "" || r.SourceIP != "" {
			fmt.Fprintf(out, "  %s / %s  %s  %s\n", r.Site, r.Name, roscope.SanitizeDisplay(r.Hostname), r.SourceIP)
		}
	}
	for _, pc := range pendingCreds {
		fmt.Fprintf(out, "  credentials -> %s (user: %s)\n", roscope.SanitizeDisplay(pc.Ref), roscope.SanitizeDisplay(pc.Cred.Username))
	}
	fmt.Fprintf(out, "Flag integrity issues: %t   Group repeats: %t\n", s.FlagIntegrity, s.GroupRepeats)
	if !yesDefault("Save configuration?", false) {
		if readErr != nil {
			return readErr
		}
		return fmt.Errorf("%w: setup canceled, nothing written", roscope.ErrInvalidOption)
	}
	for _, pc := range pendingCreds {
		if err := savePendingCredential(ctx, deps, pc.Ref, pc.Cred); err != nil {
			return err
		}
		fmt.Fprintf(out, "Stored credentials in %s (user: %s).\n", roscope.SanitizeDisplay(pc.Ref), roscope.SanitizeDisplay(pc.Cred.Username))
	}
	if err := saveNew(path, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved %s. Use roscope tui to open the viewer.\n", roscope.SanitizeDisplay(path))
	return nil
}

// Publish the complete file without replacing a config created during setup.
func saveNew(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".roscope-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := tmp.Write(data)
	if err == nil && n != len(data) {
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
	return os.Link(tmp.Name(), path)
}
