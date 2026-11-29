package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

func (a App) addModelCommands(parent *cobra.Command, agentDir *string) {
	load := func() (*invocation, error) {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir, err := config.AgentDir(cwd, *agentDir, a.Env(config.AgentDirEnv))
		if err != nil {
			return nil, err
		}
		return &invocation{App: a, agentDir: dir}, nil
	}
	complete := func(_ *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
		return a.completeModels(*agentDir, prefix), cobra.ShellCompDirectiveNoFileComp
	}
	parent.AddCommand(&cobra.Command{
		Use: "show PROVIDER/MODEL", Short: "Show the model's effective thinking and fast-mode settings",
		Args: cobra.ExactArgs(1), ValidArgsFunction: complete,
		RunE: func(cmd *cobra.Command, args []string) error {
			run, err := load()
			if err != nil {
				return err
			}
			if err := run.loadCatalog(); err != nil {
				return err
			}
			selection, err := run.Models.Lookup(args[0])
			if err != nil {
				return err
			}
			controls := selection.Model.Controls()
			levels := strings.Join(thinkingChoices(controls.ThinkingLevels), ", ")
			if levels == "" {
				levels = "(none)"
			}
			defaultLevel, _ := run.modelOptions(nil, args[0], selection.Model)
			fmt.Fprintf(cmd.OutOrStdout(), "%s\nThinking levels: %s\n", args[0], levels)
			if defaultLevel != "" {
				fmt.Fprintln(cmd.OutOrStdout(), "Default thinking:", defaultLevel)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Fast mode available:", onOff(controls.FastMode))
			return nil
		},
	})

	set := &cobra.Command{
		Use: "set PROVIDER/MODEL", Short: "Save capability overrides for one model",
		Args: cobra.ExactArgs(1), ValidArgsFunction: complete,
	}
	levels := set.Flags().StringSlice("thinking-levels", nil, "comma-separated thinking levels (empty hides the selector)")
	defaultLevel := set.Flags().String("default-thinking", "", "default level (empty uses the first enabled level)")
	fast := set.Flags().Bool("fast", false, "declare fast-mode availability")
	reset := set.Flags().Bool("reset", false, "remove this model's saved overrides")
	set.RunE = func(cmd *cobra.Command, args []string) error {
		edited := cmd.Flags().Changed("thinking-levels") || cmd.Flags().Changed("default-thinking") || cmd.Flags().Changed("fast")
		if edited == *reset {
			return errors.New("provide capability flags or --reset")
		}
		run, err := load()
		if err != nil {
			return err
		}
		if err := run.loadAvailableCatalog(); err != nil {
			return err
		}
		selection, err := run.Models.Lookup(args[0])
		if err != nil && !*reset {
			return err
		}
		var patch *config.ModelOverride
		if !*reset {
			patch = &config.ModelOverride{}
			if cmd.Flags().Changed("thinking-levels") {
				values := make([]model.Thinking, 0, len(*levels))
				for _, level := range *levels {
					values = append(values, model.Thinking(strings.TrimSpace(level)))
				}
				patch.ThinkingLevels = &values
			}
			if cmd.Flags().Changed("default-thinking") {
				level := model.Thinking(strings.TrimSpace(*defaultLevel))
				patch.DefaultThinking = &level
			}
			if cmd.Flags().Changed("fast") {
				patch.FastMode = fast
			}
		}
		if err := config.SaveModelOverride(run.agentDir, args[0], selection, patch); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Updated model settings for", terminalText(args[0]))
		return nil
	}
	parent.AddCommand(set)

	parent.AddCommand(&cobra.Command{
		Use: "refresh [PROVIDER]", Short: "Refresh configured providers' model catalogs",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			run, err := load()
			if err != nil {
				return err
			}
			if err := run.loadCatalog(); err != nil {
				return err
			}
			provider := ""
			if len(args) != 0 {
				provider = args[0]
			}
			plan := run.planCatalogRefresh(provider, true)
			if plan.empty() {
				return errors.New("no configured model catalog to refresh for this selection")
			}
			count, err := run.refreshCatalog(cmd.Context(), plan)
			if count > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Refreshed %d model catalog(s)\n", count)
			}
			return err
		},
	})

	add := &cobra.Command{
		Use: "add PROVIDER/MODEL", Short: "Register a custom Chat Completions model",
		Args: cobra.ExactArgs(1),
	}
	base := add.Flags().String("base-url", "", "OpenAI-compatible base URL, e.g. http://127.0.0.1:11434/v1")
	credential := add.Flags().String("credential-env", "", "API key environment variable (omit for a local server without auth)")
	contextTokens := add.Flags().Int("context-tokens", 8192, "context window configured on the server")
	outputTokens := add.Flags().Int("output-tokens", 2048, "maximum output tokens")
	useTools := add.Flags().Bool("tools", false, "model supports function calling")
	useImages := add.Flags().Bool("images", false, "model supports PNG and JPEG input")
	tokenField := add.Flags().String("max-tokens-field", "max_tokens", "output limit field: max_tokens or max_completion_tokens")
	omitUsage := add.Flags().Bool("omit-stream-usage", false, "omit stream_options for servers that do not accept it")
	_ = add.MarkFlagRequired("base-url")
	add.RunE = func(cmd *cobra.Command, args []string) error {
		provider, id, ok := strings.Cut(args[0], "/")
		if !ok || provider == "" || id == "" {
			return errors.New("model must use provider/model-id")
		}
		if provider == chatgpt.Provider {
			return errors.New("chatgpt is reserved for Sign in with ChatGPT")
		}
		for _, entry := range a.Models.Catalog() {
			builtIn, _, _ := strings.Cut(entry.Name, "/")
			if builtIn == provider {
				return fmt.Errorf("use a custom provider name instead of %s", terminalText(provider))
			}
		}
		endpoint, err := config.ChatCompletionsEndpoint(*base)
		if err != nil {
			return err
		}
		run, err := load()
		if err != nil {
			return err
		}
		spec := config.ProviderSpec{ID: provider, Protocol: "openai-chat-completions", Endpoint: endpoint,
			CredentialEnv: *credential, NoAuth: *credential == "", MaxTokensField: *tokenField, OmitStreamUsage: *omitUsage}
		entry := config.ModelSpec{ID: id, ContextTokens: *contextTokens, MaxOutputTokens: *outputTokens, Tools: *useTools, Images: *useImages}
		if err := config.AddCatalogModel(run.agentDir, spec, entry); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Added", terminalText(args[0]))
		return nil
	}
	parent.AddCommand(add)
}
