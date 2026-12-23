package roscopecmd

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
	"github.com/spf13/cobra"
)

func newConfigCmd(cf *commonFlags, deps Deps) *cobra.Command {
	var renderJSON bool

	cmd := &cobra.Command{
		Use:     "config",
		Aliases: []string{"co", "con", "conf", "confi"},
		Short:   "Inspect or change settings",
		Long:    "Inspect or change ROScope YAML preferences, view effective configuration, edit in an external editor, or import RouterOS TLS certificates.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("%w: unknown command %q for %q", roscope.ErrInvalidOption, args[0], cmd.CommandPath())
			}
			return cmd.Help()
		},
	}

	// config path
	cmd.AddCommand(&cobra.Command{
		Use:   "path",
		Short: "Print the config file path",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(deps.Out, path)
			return err
		},
	})

	// config render [--json]
	renderCmd := &cobra.Command{
		Use:     "render",
		Aliases: []string{"r", "re"},
		Short:   "Print the effective configuration",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			out, err := settings.RenderEffective(path, cf.overrides, renderJSON, cf.styler.darkBG)
			if err != nil {
				return err
			}
			_, err = deps.Out.Write(out)
			return err
		},
	}
	renderCmd.Flags().BoolVar(&renderJSON, "json", false, "print effective JSON")
	cmd.AddCommand(renderCmd)

	// config edit
	cmd.AddCommand(&cobra.Command{
		Use:     "edit",
		Aliases: []string{"e", "ed", "edi"},
		Short:   "Open the config file in an external editor",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			return settings.EditFile(cmd.Context(), path, func(draft string) error {
				return launchEditor(cmd.Context(), deps, draft)
			})
		},
	})

	// config import-cert <input-name> <cert-file>
	importCertCmd := &cobra.Command{
		Use:   "import-cert <input-name> <cert-file>",
		Short: "Import a CA cert, chain, or router cert into a RouterOS API/REST input",
		Long:  "Validate and normalize a PEM or DER certificate or chain (rejecting private keys) and store it inline as base64 tls_cert_b64 on the named input.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			inputName := strings.TrimSpace(args[0])
			certFile := roscope.NormalizeUserPath(args[1], deps.Env("HOME"))
			certBytes, err := os.ReadFile(certFile)
			if err != nil {
				return fmt.Errorf("%w: read certificate %s: %v", roscope.ErrInvalidOption, certFile, err)
			}
			certs, err := settings.ImportCert(cmd.Context(), path, inputName, certBytes)
			if err != nil {
				return err
			}
			fp := sha256.Sum256(certs[0].Raw)
			summary := fmt.Sprintf("Imported %d certificate(s) for input %q (subject: %s, sha256: %s)", len(certs), inputName, certs[0].Subject.String(), hex.EncodeToString(fp[:8]))
			if cf.styler.outColor {
				summary = cf.styler.outOK(summary)
			}
			_, err = fmt.Fprintln(deps.Out, summary)
			return err
		},
	}
	cmd.AddCommand(importCertCmd)

	// config set-credentials <input-name>
	setCredsCmd := &cobra.Command{
		Use:   "set-credentials <input-name>",
		Short: "Store or update login credentials for a RouterOS API/REST input",
		Long:  "Prompt for RouterOS username and hidden password and store them in the input's configured keychain: or file: credentials_ref.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _, err := cf.configPath(deps)
			if err != nil {
				return err
			}
			cfg, err := roscope.LoadConfig(path)
			if err != nil {
				return err
			}
			inputName := strings.TrimSpace(args[0])
			var target *roscope.InputSpec
			for _, in := range cfg.Inputs() {
				if in.Name == inputName {
					cp := in
					target = &cp
					break
				}
			}
			if target == nil {
				return fmt.Errorf("%w: input %q not found in %s", roscope.ErrInvalidOption, inputName, path)
			}
			if target.Type != roscope.InputRouterOSAPI && target.Type != roscope.InputRouterOSREST {
				return fmt.Errorf("%w: input %q is type %q (credentials apply to routeros-api or routeros-rest inputs)", roscope.ErrInvalidOption, inputName, target.Type)
			}
			if strings.HasPrefix(target.CredentialsRef, "env:") {
				name := strings.TrimPrefix(target.CredentialsRef, "env:")
				return fmt.Errorf("%w: input %q uses %s; export %s='user:pass' in your shell environment", roscope.ErrInvalidOption, inputName, target.CredentialsRef, name)
			}
			scanner := bufio.NewScanner(deps.In)
			fmt.Fprintf(deps.Err, "Setting credentials for %s (%s)\n", inputName, target.CredentialsRef)
			fmt.Fprint(deps.Err, "RouterOS username: ")
			if !scanner.Scan() {
				return fmt.Errorf("%w: canceled", roscope.ErrInvalidOption)
			}
			user := strings.TrimSpace(scanner.Text())
			if user == "" {
				return fmt.Errorf("%w: username cannot be empty", roscope.ErrInvalidOption)
			}
			pw, err := readHiddenPassword(deps, scanner, "RouterOS password (hidden):")
			if err != nil {
				return err
			}
			if err := savePendingCredential(cmd.Context(), deps, target.CredentialsRef, roscope.Credential{Username: user, Password: pw}); err != nil {
				return err
			}
			msg := fmt.Sprintf("Stored credentials for %q in %s (user: %s)", inputName, target.CredentialsRef, user)
			if cf.styler.outColor {
				msg = cf.styler.outOK(msg)
			}
			_, err = fmt.Fprintln(deps.Out, msg)
			return err
		},
	}
	cmd.AddCommand(setCredsCmd)

	// Hidden Notes-style helpers: get, set, unset, themes
	getCmd := &cobra.Command{
		Use:     "get KEY",
		Aliases: []string{"g", "ge"},
		Hidden:  true,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cf.getConfigValue(deps, args[0])
		},
	}
	setCmd := &cobra.Command{
		Use:     "set KEY VALUE",
		Aliases: []string{"s", "se"},
		Hidden:  true,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cf.setConfigValue(cmd.Context(), deps, args[0], args[1])
		},
	}
	unsetCmd := &cobra.Command{
		Use:     "unset KEY",
		Aliases: []string{"u", "un", "uns", "unse"},
		Hidden:  true,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cf.unsetConfigValue(cmd.Context(), deps, args[0])
		},
	}
	themesCmd := &cobra.Command{
		Use:    "themes",
		Hidden: true,
		Short:  "List CLI and TUI color themes",
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, sc := range theme.List() {
				if _, err := fmt.Fprintf(deps.Out, "%s\t%s\n", sc.ID, sc.Description); err != nil {
					return err
				}
			}
			return nil
		},
	}

	completeKeyArgs := func(command *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			var keys []string
			for _, d := range settings.Settings() {
				keys = append(keys, d.Key+"\t"+d.Label)
			}
			return keys, cobra.ShellCompDirectiveNoFileComp
		}
		if command.Name() == "set" && len(args) == 1 {
			desc, ok := settings.LookupSetting(args[0])
			if !ok {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			if desc.Key == "theme" {
				return theme.AcceptedNames(), cobra.ShellCompDirectiveNoFileComp
			}
			return desc.Options, cobra.ShellCompDirectiveNoFileComp
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	getCmd.ValidArgsFunction = completeKeyArgs
	setCmd.ValidArgsFunction = completeKeyArgs
	unsetCmd.ValidArgsFunction = completeKeyArgs

	cmd.AddCommand(getCmd, setCmd, unsetCmd, themesCmd)

	// Per-setting subcommands: theme, color, tui-default (alias tui.default), metrics-interval (alias metrics_interval)
	for _, setting := range settings.Settings() {
		cmd.AddCommand(cf.configSettingCmd(deps, setting))
	}

	return cmd
}

func (cf *commonFlags) configSettingCmd(deps Deps, setting settings.Setting) *cobra.Command {
	name := strings.NewReplacer(".", "-", "_", "-").Replace(setting.Key)
	command := &cobra.Command{
		Use:   name,
		Short: setting.Label,
		Long:  setting.Help,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("%w: unknown command %q for %q", roscope.ErrInvalidOption, args[0], cmd.CommandPath())
			}
			return cmd.Help()
		},
	}
	if name != setting.Key {
		command.Aliases = []string{setting.Key}
	}

	command.AddCommand(&cobra.Command{
		Use:   "get",
		Short: "Print the current value",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return cf.getConfigValue(deps, setting.Key)
		},
	})

	setCmd := &cobra.Command{
		Use:   "set VALUE",
		Short: "Save a new value",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cf.setConfigValue(cmd.Context(), deps, setting.Key, args[0])
		},
	}
	if setting.Key == "theme" {
		setCmd.ValidArgs = theme.AcceptedNames()
	} else {
		setCmd.ValidArgs = append(setCmd.ValidArgs, setting.Options...)
	}

	unsetCmd := &cobra.Command{
		Use:   "unset",
		Short: "Remove the saved value",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cf.unsetConfigValue(cmd.Context(), deps, setting.Key)
		},
	}
	command.AddCommand(setCmd, unsetCmd)

	if len(setting.Options) > 0 {
		listCmd := &cobra.Command{
			Use:   "list",
			Short: "List available values",
			Args:  cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				if setting.Key == "theme" {
					return writeThemeList(deps.Out, cf.styler)
				}
				for _, opt := range setting.Options {
					if _, err := fmt.Fprintln(deps.Out, opt); err != nil {
						return err
					}
				}
				return nil
			},
		}
		command.AddCommand(listCmd)
	}
	return command
}

func (cf *commonFlags) getConfigValue(deps Deps, key string) error {
	path, _, err := cf.configPath(deps)
	if err != nil {
		return err
	}
	snap, err := settings.Inspect(path, cf.overrides)
	if err != nil {
		return err
	}
	val, err := snap.Effective.Get(key)
	if err != nil {
		return fmt.Errorf("%w: %v", roscope.ErrInvalidOption, err)
	}
	if s, ok := val.(string); ok {
		_, err = fmt.Fprintln(deps.Out, s)
		return err
	}
	return json.NewEncoder(deps.Out).Encode(val)
}

func (cf *commonFlags) setConfigValue(ctx context.Context, deps Deps, key, value string) error {
	path, _, err := cf.configPath(deps)
	if err != nil {
		return err
	}
	if _, err := settings.ParseValue(key, value); err != nil {
		return fmt.Errorf("%w: %v", roscope.ErrInvalidOption, err)
	}
	if _, err := settings.Change(ctx, path, key, value, false, nil, cf.overrides); err != nil {
		return err
	}
	cf.warnConfigOverrides(deps, key)
	return nil
}

func (cf *commonFlags) unsetConfigValue(ctx context.Context, deps Deps, key string) error {
	path, _, err := cf.configPath(deps)
	if err != nil {
		return err
	}
	if _, ok := settings.LookupSetting(key); !ok {
		return fmt.Errorf("%w: unknown key %q", roscope.ErrInvalidOption, key)
	}
	if _, err := settings.Change(ctx, path, key, "", true, nil, cf.overrides); err != nil {
		return err
	}
	cf.warnConfigOverrides(deps, key)
	return nil
}

func (cf *commonFlags) warnConfigOverrides(deps Deps, key string) {
	desc, ok := settings.LookupSetting(key)
	if ok {
		key = desc.Key
	}
	for _, ov := range cf.overrides {
		if ov.Key == key {
			name := strings.TrimPrefix(ov.Source, "env ")
			name = strings.TrimPrefix(name, "flag ")
			msg := fmt.Sprintf("%s remains overridden by %s", key, name)
			if cf.styler.errColor {
				msg = cf.styler.errWarn(msg)
			}
			_, _ = fmt.Fprintln(deps.Err, msg)
			return
		}
	}
}

func launchEditor(ctx context.Context, deps Deps, draftPath string) error {
	if deps.Edit != nil {
		return deps.Edit(ctx, draftPath)
	}
	editor := strings.TrimSpace(deps.Env("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(deps.Env("EDITOR"))
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	args := append(parts[1:], draftPath)
	c := exec.CommandContext(ctx, parts[0], args...)
	c.Stdin = deps.In
	c.Stdout = deps.Out
	c.Stderr = deps.Err
	return c.Run()
}
