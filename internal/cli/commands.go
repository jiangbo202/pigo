package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/jiangbo202/pigo/internal/config"
)

func (a App) Run(ctx context.Context, args []string) int {
	a.credentialCommands = &credentialCommands{}
	a.childModels = &childModels{}
	defer a.childModels.close()
	if a.Env == nil {
		a.Env = func(string) string { return "" }
	}
	version := Version
	if Commit != "" {
		version += " (commit " + Commit + ")"
	}
	root := &cobra.Command{
		Use:           "pigo",
		Short:         "A terminal coding agent",
		Long:          "Pigo is a terminal coding agent. Start an interactive session, run a prompt, or manage sessions and extensions.",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 0 {
				return fmt.Errorf("unexpected argument %q", args[0])
			}
			return nil
		},
	}
	root.SetIn(a.Input)
	root.SetOut(a.Output)
	root.SetErr(a.Diagnostics)
	root.SetVersionTemplate("pigo {{.Version}}\n")
	root.CompletionOptions.DisableDescriptions = true
	agentDir := root.PersistentFlags().String("agent-dir", "", "directory for user instructions, trust and sessions")
	_ = root.MarkPersistentFlagDirname("agent-dir")
	sessionDir := root.PersistentFlags().String("session-dir", "", "store and find sessions in this directory")
	_ = root.MarkPersistentFlagDirname("session-dir")

	flags := root.Flags()
	flags.SetInterspersed(false)
	var packageLocal, packageInstallEnable bool
	run := a.bindCommand(flags, agentDir, sessionDir, &packageLocal, &packageInstallEnable)
	exit := exitOK
	execute := func(ctx context.Context, overrides ...string) error {
		for i := 0; i < len(overrides); i += 2 {
			if err := flags.Set(overrides[i], overrides[i+1]); err != nil {
				return err
			}
		}
		explicit := make(map[string]bool)
		flags.Visit(func(f *pflag.Flag) { explicit[f.Name] = true })
		exit = run(ctx, explicit)
		return nil
	}
	root.RunE = func(cmd *cobra.Command, _ []string) error { return execute(cmd.Context()) }

	add := func(parent *cobra.Command, use, short, option, value string, required bool) *cobra.Command {
		args := cobra.NoArgs
		if required {
			args = cobra.ExactArgs(1)
		}
		child := &cobra.Command{Use: use, Short: short, Args: args}
		child.RunE = func(cmd *cobra.Command, args []string) error {
			selected := value
			if required {
				selected = args[0]
			}
			return execute(cmd.Context(), option, selected)
		}
		parent.AddCommand(child)
		return child
	}
	group := func(name, short string) *cobra.Command {
		cmd := &cobra.Command{Use: name, Short: short, Args: cobra.NoArgs}
		cmd.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
		root.AddCommand(cmd)
		return cmd
	}

	sessions := group("session", "List, resume, and manage saved sessions")
	add(sessions, "list", "List saved sessions", "list-sessions", "true", false)
	add(sessions, "history ID", "Show branch checkpoints", "history", "", true)
	add(sessions, "export ID", "Export a session as JSONL", "export-session", "", true)
	add(sessions, "delete ID", "Delete a saved session", "delete-session", "", true)
	resume := &cobra.Command{Use: "resume ID", Short: "Resume a saved session", Args: cobra.ExactArgs(1)}
	prompt := resume.Flags().StringP("prompt", "p", "", "run a prompt in the resumed session")
	other := resume.Flags().Bool("allow-other-workspace", false, "confirm resuming from a different working directory")
	resume.RunE = func(cmd *cobra.Command, args []string) error {
		return execute(cmd.Context(), "resume", args[0], "prompt", *prompt, "allow-other-workspace", fmt.Sprint(*other))
	}
	sessions.AddCommand(resume)
	a.addSessionHTML(sessions, agentDir, sessionDir)
	a.addSessionImport(sessions, agentDir, sessionDir)
	a.addChangeCommands(sessions, agentDir, sessionDir, &exit)

	models := group("model", "Inspect and update model capabilities")
	add(models, "list", "List models and capabilities", "list-models", "true", false)
	a.addModelCommands(models, agentDir)
	packages := group("package", "Install and manage extension packages")
	packages.PersistentFlags().BoolVarP(&packageLocal, "local", "l", false, "manage packages in this project")
	add(packages, "list", "List installed packages", "packages", "true", false)
	install := add(packages, "install SOURCE", "Install and activate a local or GitHub package", "package-install", "", true)
	install.Long = "Install and activate a local package directory or a pinned GitHub package (github:OWNER/REPO/ID@VERSION). Use --enable=false to install without activating."
	install.Flags().BoolVar(&packageInstallEnable, "enable", true, "activate the installed version and authorize its executable tools")
	install.ValidArgsFunction = func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveFilterDirs
	}
	add(packages, "enable ID@VERSION", "Activate a pinned package version and authorize its tools", "package-enable", "", true)
	add(packages, "disable ID", "Deactivate a package", "package-disable", "", true)
	add(group("config", "Inspect effective configuration"), "show", "Show settings and their sources", "show-config", "true", false)
	a.addDoctor(root, agentDir, sessionDir, &exit)
	add(group("resource", "Discover available extension resources"), "list", "List skills, templates, themes and extensions", "resources", "true", false)

	var updateMain bool
	update := &cobra.Command{
		Use:   "update",
		Short: "Update Pigo itself using Go",
		Long:  "Update the running Pigo executable using Go. By default, select the latest tagged version. Use --main to follow GitHub's main branch. Updates never downgrade the installed version.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := updatePigo(cmd.Context(), updateMain, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
				code := exitRun
				if errors.Is(err, context.Canceled) {
					code = exitCanceled
				}
				exit = a.fail(code, err)
			}
			return nil
		},
	}
	update.Flags().BoolVar(&updateMain, "main", false, "update from the GitHub main branch")
	root.AddCommand(update)

	_ = root.RegisterFlagCompletionFunc("model", func(_ *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
		return a.completeModels(*agentDir, prefix), cobra.ShellCompDirectiveNoFileComp
	})
	root.InitDefaultHelpFlag()
	root.InitDefaultVersionFlag()
	flags.AddFlagSet(root.PersistentFlags())
	root.SetArgs(legacyFlagNames(args, flags))
	if err := root.ExecuteContext(ctx); err != nil {
		return a.fail(exitUsage, err)
	}
	return exit
}

func (a App) completeModels(agentDir, prefix string) []string {
	var names []string
	if a.Models != nil {
		for _, item := range a.Models.Catalog() {
			names = append(names, item.Name)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		if dir, err := config.AgentDir(cwd, agentDir, a.Env(config.AgentDirEnv)); err == nil {
			if specs, _, err := config.LoadCatalog(dir); err == nil {
				for _, spec := range specs {
					for _, model := range spec.Models {
						names = append(names, spec.ID+"/"+model.ID)
					}
				}
			}
		}
	}
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(name string) bool { return !strings.HasPrefix(name, prefix) })
}

// The standard flag package accepted single-dash long names. Preserve them
// without rewriting values such as -p "-version" or arguments following --.
func legacyFlagNames(args []string, flags *pflag.FlagSet) []string {
	normalized := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(normalized, args[i:]...)
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			normalized = append(normalized, arg)
			continue
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "p" && strings.HasPrefix(arg, "--") {
			arg = "--prompt" + strings.TrimPrefix(arg, "--p")
			name = "prompt"
		}
		flag := flags.Lookup(name)
		if flag == nil && len(name) == 1 && !strings.HasPrefix(arg, "--") {
			flag = flags.ShorthandLookup(name)
		}
		if flag != nil && len(name) > 1 && !strings.HasPrefix(arg, "--") {
			arg = "-" + arg
		}
		normalized = append(normalized, arg)
		if flag != nil && flag.NoOptDefVal == "" && !hasValue && i+1 < len(args) {
			i++
			normalized = append(normalized, args[i])
		}
	}
	return normalized
}
