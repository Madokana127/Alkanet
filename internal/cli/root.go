package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Madokana127/alkanet/internal/config"
	"github.com/Madokana127/alkanet/internal/daemon"
	"github.com/Madokana127/alkanet/internal/settings"
	"github.com/Madokana127/alkanet/internal/stats"
	"github.com/Madokana127/alkanet/internal/term"
)

const Version = "1.1.0"

func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "aknt",
		Short:         "A universal model manager",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			return runDashboard(p)
		},
	}

	root.SetHelpFunc(printHelp)
	root.SetVersionTemplate("Alkanet {{.Version}}\n")
	root.InitDefaultVersionFlag()
	root.Flags().Lookup("version").Usage = "Show the installed version"
	root.CompletionOptions.DisableDefaultCmd = true

	root.AddCommand(
		cmdVersion(),
		cmdOn(),
		cmdOff(),
		cmdStatus(),
		cmdUse(),
		cmdAgent(),
		cmdConfig(),
		cmdKey(),
		cmdRouter(),
		cmdTest(),
		cmdModels(),
		cmdStats(),
		cmdCompletion(root),
	)
	return root
}

func cmdVersion() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the installed version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "Alkanet %s\n", Version)
		},
	}
}

func cmdOn() *cobra.Command {
	return &cobra.Command{
		Use:   "on",
		Short: "Connect Claude Code to the global route",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			cfg, err := config.Load(p)
			if err != nil {
				return err
			}
			if _, ok := cfg.Routes[cfg.Default]; !ok {
				return fmt.Errorf("no route configured for default tier %s; run aknt use --provider <name> or edit %s", cfg.Default, p.Config)
			}
			s := term.Detect()
			if !daemon.Alive(cfg.Listen) {
				if err := daemon.Spawn(p); err != nil {
					return err
				}
				if !daemon.WaitAlive(cfg.Listen, 8*time.Second) {
					return fmt.Errorf("router failed to start; see aknt router logs (%s)", p.Log)
				}
				fmt.Println(s.Ok("Router started at http://" + cfg.Listen))
			}
			tok, err := settings.EnsureRouterToken(p)
			if err != nil {
				return err
			}
			base := "http://" + cfg.Listen
			if err := settings.Enable(p, base, cfg.Effort, cfg.Default, tok); err != nil {
				return err
			}
			fmt.Println(s.Ok("Routing enabled"))
			fmt.Println(s.Dim("Start a new Claude Code session. To disconnect, run aknt off."))
			return nil
		},
	}
}

func cmdOff() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "Restore the previous Claude Code settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			return restoreClaude(p)
		},
	}
}

func restoreClaude(p config.Paths) error {
	if err := settings.Disable(p); err != nil {
		return err
	}
	s := term.Detect()
	fmt.Println(s.Ok("Claude Code settings restored"))
	fmt.Println(s.Dim("To stop the router, run aknt router stop."))
	return nil
}

func cmdStatus() *cobra.Command {
	var asJSON, check bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show router and vault status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			return runStatus(p, asJSON, check)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write status as JSON")
	cmd.Flags().BoolVar(&check, "check", false, "Check the environment and local configuration files")
	return cmd
}

func cmdUse() *cobra.Command {
	var provider, requestedModel string
	cmd := &cobra.Command{
		Use:     "use",
		Short:   "Switch all five global routes to a provider",
		Args:    cobra.NoArgs,
		Example: "aknt use --provider deepseek --model deepseek-v4-pro",
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			var model string
			if err := config.Update(p, func(cfg *config.AppConfig) error {
				var err error
				model, err = providerModel(*cfg, provider, requestedModel)
				if err != nil {
					return err
				}
				for _, tier := range config.Tiers {
					cfg.Routes[tier] = config.Route{Provider: provider, Model: model}
				}
				return nil
			}); err != nil {
				return err
			}
			s := term.Detect()
			fmt.Println(s.Ok(fmt.Sprintf("All five global routes now use %s/%s", provider, model)))
			return nil
		},
	}
	cmd.Flags().StringVarP(&provider, "provider", "p", "", "Use provider `name`")
	cmd.Flags().StringVarP(&requestedModel, "model", "m", "", "Use model `id` instead of the provider default")
	_ = cmd.MarkFlagRequired("provider")
	return cmd
}

func providerModel(cfg config.AppConfig, name, model string) (string, error) {
	provider, ok := cfg.Providers[name]
	if !ok {
		return "", fmt.Errorf("unknown provider: %s", name)
	}
	if model == "" {
		model = provider.EffectiveModel()
	}
	if strings.TrimSpace(model) == "" {
		return "", fmt.Errorf("%s has no default model; specify --model <id>", name)
	}
	return model, nil
}

func cmdConfig() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "config",
		Short: "Show or manage the configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			cfg, err := config.Load(p)
			if err != nil {
				return err
			}
			s := term.Detect()
			fmt.Println(s.Section("Configuration"))
			fmt.Printf("  config.toml  %s\n", p.Config)
			fmt.Printf("  listen       %s\n", cfg.Listen)
			fmt.Printf("  default      %s  effort=%s\n", cfg.Default, cfg.Effort)
			printRoutes(cfg, s)
			fmt.Println(s.Section("Providers"))
			names := sortedProviderNames(cfg.Providers)
			for _, name := range names {
				pr := cfg.Providers[name]
				endpoint := pr.BaseURL
				if pr.Endpoint != "" {
					endpoint = pr.Endpoint
				}
				fmt.Printf("  %-12s %-20s %s (%s, %s)\n", name, pr.Display(name), endpoint, pr.EffectiveModel(), pr.EffectiveProtocol())
			}
			return nil
		},
	}
	reset := &cobra.Command{
		Use:   "reset",
		Short: "Restore the built-in configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !force {
				return errors.New("reset overwrites config.toml; use aknt config reset --force to confirm")
			}
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			if err := config.ResetDefaultTOML(p); err != nil {
				return err
			}
			fmt.Println(term.Detect().Ok("Restored the built-in configuration: " + p.Config))
			return nil
		},
	}
	reset.Flags().BoolVar(&force, "force", false, "Confirm overwriting config.toml")
	_ = reset.MarkFlagRequired("force")
	c.AddCommand(
		&cobra.Command{
			Use:   "path",
			Short: "Print the configuration file path",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				if err := config.EnsureDefaults(p); err != nil {
					return err
				}
				fmt.Println(p.Config)
				return nil
			},
		},
		&cobra.Command{
			Use:   "edit",
			Short: "Open config.toml in $EDITOR",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				if err := config.EnsureDefaults(p); err != nil {
					return err
				}
				ed := strings.TrimSpace(os.Getenv("EDITOR"))
				if ed == "" {
					if os.PathSeparator == '\\' {
						ed = "notepad"
					} else {
						ed = "vi"
					}
				}
				ec := exec.Command(ed, p.Config)
				ec.Stdin = os.Stdin
				ec.Stdout = os.Stdout
				ec.Stderr = os.Stderr
				if err := ec.Run(); err != nil {
					return err
				}
				if _, err := config.Load(p); err != nil {
					return fmt.Errorf("saved configuration is invalid: %w", err)
				}
				fmt.Println(term.Detect().Ok("Configuration is valid and will reload automatically."))
				return nil
			},
		},
		reset,
	)
	return c
}

func cmdKey() *cobra.Command {
	var addProvider, listProvider, removeProvider, clearProvider, key string
	var fromStdin bool
	var index int
	k := &cobra.Command{
		Use:   "key",
		Short: "Manage encrypted API keys",
	}

	addCmd := &cobra.Command{
		Use:     "add",
		Short:   "Add API keys to a provider",
		Long:    "Add API keys to a provider. Choose exactly one of --stdin or --key.",
		Args:    cobra.NoArgs,
		Example: "aknt key add --provider deepseek --stdin",
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			stdinData := key
			if fromStdin {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				stdinData = string(b)
			}
			if strings.TrimSpace(stdinData) == "" {
				return errors.New("no API keys provided; use --stdin or --key <value>")
			}
			out, err := daemon.VaultCall(p, stdinData, "add", addProvider, "--stdin")
			if err != nil {
				return err
			}
			var res struct {
				Added int `json:"added"`
				Total int `json:"total"`
			}
			_ = json.Unmarshal(out, &res)
			s := term.Detect()
			if res.Added == 0 {
				fmt.Println(s.Warn("The keys are already in the pool."))
			} else {
				fmt.Println(s.Ok(fmt.Sprintf("%s: added %d (pool size: %d)", addProvider, res.Added, res.Total)))
			}
			return nil
		},
	}

	addCmd.Flags().StringVar(&key, "key", "", "Add a single API key `value`")
	addCmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read one or more API keys from standard input")
	addCmd.MarkFlagsOneRequired("stdin", "key")
	addCmd.MarkFlagsMutuallyExclusive("stdin", "key")

	lsCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List masked API keys for a provider",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			out, err := daemon.VaultCall(p, "", "list", listProvider)
			if err != nil {
				return err
			}
			var keys []string
			if err := json.Unmarshal(out, &keys); err != nil {
				return err
			}
			s := term.Detect()
			if len(keys) == 0 {
				fmt.Println(s.Warn("No API keys for " + listProvider))
				return nil
			}
			for i, key := range keys {
				fmt.Printf("  %d  %s\n", i+1, maskKey(key))
			}
			fmt.Println(s.Dim(fmt.Sprintf("Total keys: %d", len(keys))))
			return nil
		},
	}

	rmCmd := &cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "Remove one API key by its list index",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if index < 1 {
				return errors.New("--index must be a positive integer")
			}
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			out, err := daemon.VaultCall(p, "", "rm", removeProvider, strconv.Itoa(index))
			if err != nil {
				return err
			}
			var res struct {
				Remaining int `json:"remaining"`
			}
			_ = json.Unmarshal(out, &res)
			fmt.Println(term.Detect().Ok(fmt.Sprintf("Removed key %d; %d remaining", index, res.Remaining)))
			return nil
		},
	}
	rmCmd.Flags().IntVarP(&index, "index", "i", 0, "Remove the key at 1-based `index` from key list")
	_ = rmCmd.MarkFlagRequired("index")

	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Remove all API keys for a provider",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			if _, err := daemon.VaultCall(p, "", "clear", clearProvider); err != nil {
				return err
			}
			fmt.Println(term.Detect().Ok("Cleared all API keys for " + clearProvider))
			return nil
		},
	}
	for _, entry := range []struct {
		cmd      *cobra.Command
		provider *string
	}{{addCmd, &addProvider}, {lsCmd, &listProvider}, {rmCmd, &removeProvider}, {clearCmd, &clearProvider}} {
		entry.cmd.Flags().StringVarP(entry.provider, "provider", "p", "", "Select provider `name`")
		_ = entry.cmd.MarkFlagRequired("provider")
	}

	sealCmd := &cobra.Command{
		Use:   "seal",
		Short: "Import plaintext keys.env into the encrypted vault",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			out, err := daemon.VaultCall(p, "", "seal")
			if err != nil {
				return err
			}
			var res struct {
				Imported int `json:"imported"`
				Entries  int `json:"entries"`
			}
			_ = json.Unmarshal(out, &res)
			fmt.Println(term.Detect().Ok(fmt.Sprintf("Encrypted %d entries (%d imported from plaintext)", res.Entries, res.Imported)))
			return nil
		},
	}

	rekeyCmd := &cobra.Command{
		Use:   "rekey",
		Short: "Rotate the vault key or change the vault mode",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			out, err := daemon.VaultCall(p, "", "rekey")
			if err != nil {
				return err
			}
			var res struct {
				Mode    string `json:"mode"`
				Entries int    `json:"entries"`
			}
			_ = json.Unmarshal(out, &res)
			fmt.Println(term.Detect().Ok(fmt.Sprintf("Rotated the vault key: %s, %d entries", res.Mode, res.Entries)))
			return nil
		},
	}

	k.AddCommand(addCmd, lsCmd, rmCmd, clearCmd, sealCmd, rekeyCmd)
	return k
}

func cmdRouter() *cobra.Command {
	var lines int
	r := &cobra.Command{
		Use:   "router",
		Short: "Manage the router daemon",
	}
	logs := &cobra.Command{
		Use:   "logs",
		Short: "Show recent router log entries",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if lines <= 0 {
				return errors.New("--lines must be a positive integer")
			}
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			txt, err := daemon.TailLog(p.Log, lines)
			if err != nil {
				return err
			}
			if txt == "" {
				fmt.Println("No log entries.")
			} else {
				fmt.Println(txt)
			}
			return nil
		},
	}
	logs.Flags().IntVarP(&lines, "lines", "n", 40, "Show the last `count` lines")

	r.AddCommand(
		&cobra.Command{
			Use:   "start",
			Short: "Start alkanetd",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				cfg, err := config.Load(p)
				if err != nil {
					return err
				}
				s := term.Detect()
				if daemon.Alive(cfg.Listen) {
					fmt.Println(s.Ok("Router is already running at http://" + cfg.Listen))
					return nil
				}
				if err := daemon.Spawn(p); err != nil {
					return err
				}
				if !daemon.WaitAlive(cfg.Listen, 8*time.Second) {
					return fmt.Errorf("router failed to start; see aknt router logs (%s)", p.Log)
				}
				fmt.Println(s.Ok("Router started at http://" + cfg.Listen))
				return nil
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "Stop alkanetd",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				cfg, err := config.Load(p)
				if err != nil {
					return err
				}
				stopped, err := daemon.Stop(p, cfg.Listen)
				if err != nil {
					return err
				}
				s := term.Detect()
				if stopped {
					fmt.Println(s.Ok("Router stopped"))
				} else {
					fmt.Println(s.Warn("Router is not running"))
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "restart",
			Short: "Restart alkanetd",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				cfg, err := config.Load(p)
				if err != nil {
					return err
				}
				if _, err := daemon.Stop(p, cfg.Listen); err != nil {
					return err
				}
				if err := daemon.Spawn(p); err != nil {
					return err
				}
				if !daemon.WaitAlive(cfg.Listen, 8*time.Second) {
					return fmt.Errorf("router failed to start; see aknt router logs (%s)", p.Log)
				}
				fmt.Println(term.Detect().Ok("Router restarted at http://" + cfg.Listen))
				return nil
			},
		},
		logs,
		&cobra.Command{
			Use:    "ensure",
			Hidden: true,
			Args:   cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p, err := config.LoadPaths()
				if err != nil {
					return err
				}
				cfg, err := config.Load(p)
				if err != nil {
					return err
				}
				if !daemon.Alive(cfg.Listen) {
					if err := daemon.Spawn(p); err != nil {
						return err
					}
					daemon.WaitAlive(cfg.Listen, 5*time.Second)
				}
				return nil
			},
		},
	)
	return r
}

func cmdTest() *cobra.Command {
	var target string
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Send a test request to the router or an upstream provider",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			return runTest(p, target)
		},
	}
	cmd.Flags().StringVarP(&target, "target", "t", "router", "Test `target`: router, all, or a provider name")
	return cmd
}

func cmdModels() *cobra.Command {
	var provider string
	cmd := &cobra.Command{
		Use:   "models",
		Short: "List available models from a provider",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			return runModels(p, provider)
		},
	}
	cmd.Flags().StringVarP(&provider, "provider", "p", "", "Query provider `name`")
	_ = cmd.MarkFlagRequired("provider")
	return cmd
}

func cmdStats() *cobra.Command {
	var days int
	var by string
	var asJSON, force bool
	c := &cobra.Command{
		Use:   "stats",
		Short: "Show usage statistics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if days <= 0 {
				return errors.New("--days must be a positive integer")
			}
			switch by {
			case "", "model", "provider", "tier":
			default:
				return fmt.Errorf("invalid --by value %q; choose model, provider, or tier", by)
			}

			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			f, err := stats.Load(p.Stats)
			if err != nil {
				return err
			}
			rep := stats.Aggregate(f, days)
			if asJSON {
				b, _ := json.MarshalIndent(rep, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			fmt.Print(stats.Render(rep, term.Detect(), by))
			return nil
		},
	}
	c.Flags().IntVarP(&days, "days", "d", 7, "Include the last `count` days")
	c.Flags().StringVar(&by, "by", "", "Show one text breakdown by `dimension`: model, provider, or tier")
	c.Flags().BoolVar(&asJSON, "json", false, "Write the complete usage report as JSON")
	reset := &cobra.Command{
		Use:   "reset",
		Short: "Clear all usage statistics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			if !force {
				fmt.Print("Clear all usage statistics? [y/N] ")
				line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				ans := strings.ToLower(strings.TrimSpace(line))
				if ans != "y" && ans != "yes" {
					fmt.Println("Cancelled.")
					return nil
				}
			}
			if err := os.Remove(p.Stats); err != nil && !os.IsNotExist(err) {
				return err
			}
			fmt.Println(term.Detect().Ok("Usage statistics cleared"))
			return nil
		},
	}
	reset.Flags().BoolVar(&force, "force", false, "Clear statistics without prompting")
	c.AddCommand(reset)
	return c
}

func cmdCompletion(root *cobra.Command) *cobra.Command {
	var shell string
	cmd := &cobra.Command{
		Use:   "completion",
		Short: "Generate a shell completion script",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			switch shell {
			case "bash":
				return root.GenBashCompletionV2(out, true)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(out)
			default:
				return fmt.Errorf("unsupported shell: %s", shell)
			}
		},
	}
	cmd.Flags().StringVarP(&shell, "shell", "s", "", "Generate a script for `shell`: bash, zsh, fish, or powershell")
	_ = cmd.MarkFlagRequired("shell")
	_ = cmd.RegisterFlagCompletionFunc("shell", cobra.FixedCompletions([]string{"bash", "zsh", "fish", "powershell"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func runDashboard(p config.Paths) error {
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}
	st, err := settings.Read(p.Settings)
	if err != nil {
		return err
	}
	s := term.Detect()
	mode := "Claude"
	bu := settings.BaseURL(st)
	if bu == agentBase(cfg.Listen, "default") || bu == agentBase(cfg.Listen, "claude") {
		if daemon.Alive(cfg.Listen) {
			mode = "Router"
		} else {
			mode = "Router (stopped)"
		}
		if profile, exists := cfg.Agents["claude"]; exists && bu == agentBase(cfg.Listen, "claude") {
			mode += " · claude"
			cfg.Default, cfg.Effort, cfg.Routes = profile.Default, profile.Effort, profile.Routes
		}
	} else if bu != "" {
		mode = "Claude (legacy direct)"
	}

	fmt.Printf("%s %s\n", s.Bold("Mode"), mode)
	fmt.Printf("%s %s %s\n", s.Bold("Default"), s.Tier(config.TierLabel(cfg.Default)), cfg.Effort)
	fmt.Println(s.Bold("Route List"))
	printRoutes(cfg, s)

	fmt.Println(s.Bold("API Key"))
	counts, err := fetchKeyCounts(p)
	if err != nil {
		fmt.Printf("    %s Vault unavailable: %v\n", s.Yellow("!"), err)
	} else {
		for _, name := range sortedProviderNames(cfg.Providers) {
			cnt := counts[name]
			if cnt > 0 {
				fmt.Printf("    %s %s (%d)\n", s.Green("✓"), name, cnt)
			} else {
				fmt.Printf("    %s %s\n", s.Red("✗"), name)
			}
		}
	}
	fmt.Println(s.Dim("For commands and options, run aknt help."))
	return nil
}

func runStatus(p config.Paths, asJSON, check bool) error {
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}
	st, err := settings.Read(p.Settings)
	if err != nil {
		return err
	}
	h, _ := daemon.Health(cfg.Listen)
	alive := daemon.IsHealthy(h)

	var vaultStatus map[string]any
	if out, err := daemon.VaultCall(p, "", "status"); err == nil {
		_ = json.Unmarshal(out, &vaultStatus)
	}

	claudePath, _ := exec.LookPath("claude")
	claudeVer := ""
	if claudePath != "" {
		if out, err := exec.Command(claudePath, "--version").Output(); err == nil {
			claudeVer = strings.TrimSpace(string(out))
		}
	}

	type fileCheck struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		Mode  string `json:"mode,omitempty"`
		Error string `json:"error,omitempty"`
	}
	var files []fileCheck
	if check {
		for _, file := range []fileCheck{{Name: "config.toml", Path: p.Config}, {Name: "settings.json", Path: p.Settings}} {
			if fi, err := os.Stat(file.Path); err == nil {
				file.Mode = fmt.Sprintf("%04o", fi.Mode().Perm())
			} else {
				file.Error = "File unavailable"
			}
			files = append(files, file)
		}
	}

	if asJSON {
		payload := map[string]any{
			"version":      Version,
			"listen":       cfg.Listen,
			"default":      cfg.Default,
			"effort":       cfg.Effort,
			"router_alive": alive,
			"health":       h,
			"routes":       cfg.Routes,
			"providers":    sortedProviderNames(cfg.Providers),
			"agents":       agentStatuses(p, cfg, h),
			"vault":        vaultStatus,
			"settings":     p.Settings,
			"base_url":     settings.BaseURL(st),
			"claude": map[string]any{
				"path":    claudePath,
				"version": claudeVer,
			},
		}
		if check {
			payload["checks"] = map[string]any{"config_directory": p.Home, "files": files}
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(b))
		return nil
	}

	s := term.Detect()
	fmt.Println(s.Section("Router"))
	if alive {
		fmt.Println("  " + s.Ok("Running at http://"+cfg.Listen))
		if up, ok := h["uptime_s"]; ok {
			fmt.Printf("  uptime   %v s\n", up)
		}
		if ver, ok := h["version"]; ok {
			fmt.Printf("  version  %v\n", ver)
		}
	} else {
		fmt.Println("  " + s.Warn("Not running at http://"+cfg.Listen+"; use aknt router start"))
	}

	fmt.Println(s.Section("Vault"))
	if vaultStatus != nil {
		enc, _ := vaultStatus["encrypted"].(bool)
		if enc {
			fmt.Printf("  %s · %v · %v entries\n", p.KeysEnc, vaultStatus["mode"], vaultStatus["entries"])
		} else {
			fmt.Println("  " + s.Warn("No encrypted vault; run aknt key seal to import keys.env"))
		}
	} else {
		fmt.Println("  " + s.Warn("Vault unavailable; check that alkanetd is installed"))
	}

	if !check {
		return nil
	}

	fmt.Println(s.Section("Environment Check"))
	fmt.Printf("  aknt     %s\n", Version)
	fmt.Printf("  Config directory: %s\n", p.Home)
	if claudePath != "" {
		fmt.Printf("  claude   %s (%s)\n", claudePath, claudeVer)
	} else {
		fmt.Println("  claude   " + s.Warn("Not found on PATH"))
	}
	for _, file := range files {
		if file.Error == "" {
			fmt.Printf("  %-14s %s  %s\n", file.Name, file.Mode, file.Path)
		} else {
			fmt.Printf("  %-14s %s\n", file.Name, s.Warn(file.Error))
		}
	}
	return nil
}

func runModels(p config.Paths, provName string) error {
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}
	pr, ok := cfg.Providers[provName]
	if !ok {
		return fmt.Errorf("unknown provider: %s", provName)
	}
	key, err := providerDiagnosticKey(p, provName, pr)
	if err != nil {
		return err
	}
	path := "/v1/models"
	if pr.EffectiveProtocol() == "gemini" {
		path = "/v1beta/models"
	}
	u, err := providerURL(pr, path)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	setProviderHeaders(req, pr, key)
	resp, err := upstreamHTTPClient(25 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		Models []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("model list returned HTTP %d: %s", resp.StatusCode, snippet(string(body), 800))
	}
	if json.Unmarshal(body, &parsed) == nil && (parsed.Data != nil || parsed.Models != nil) {
		for _, m := range parsed.Data {
			fmt.Printf("%s\t%s\n", m.ID, m.DisplayName)
		}
		for _, m := range parsed.Models {
			fmt.Printf("%s\t%s\n", m.Name, m.DisplayName)
		}
		return nil
	}
	fmt.Printf("The endpoint did not return a standard %s response:\n", path)
	fmt.Println(snippet(string(body), 800))
	return nil
}

func runTest(p config.Paths, target string) error {
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}
	s := term.Detect()
	switch target {
	case "router":
		if !daemon.Alive(cfg.Listen) {
			return errors.New("router is not running; use aknt router start")
		}
		tok, err := settings.EnsureRouterToken(p)
		if err != nil {
			return err
		}
		u := "http://" + cfg.Listen + "/v1/messages"
		payload, _ := json.Marshal(map[string]any{
			"model":      "alkanet-" + cfg.Default,
			"max_tokens": 16,
			"messages":   []map[string]string{{"role": "user", "content": "say ok"}},
		})
		req, _ := http.NewRequest(http.MethodPost, u, bytes.NewReader(payload))
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("content-type", "application/json")
		req.Header.Set("x-api-key", tok)
		client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: nil}}
		fmt.Println(s.Section("POST " + u))
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("HTTP %d\n%s\n", resp.StatusCode, snippet(string(body), 800))
		if resp.StatusCode == 200 {
			fmt.Println(s.Ok("Router test passed"))
			return nil
		}
		return errors.New("router test failed; see aknt router logs")
	case "all":
		fails := 0
		for _, name := range sortedProviderNames(cfg.Providers) {
			if err := testProvider(p, cfg, name, s); err != nil {
				fmt.Println(s.Fail(name + ": " + err.Error()))
				fails++
			}
		}
		if fails > 0 {
			return fmt.Errorf("%d providers failed the test", fails)
		}
		return nil
	default:
		return testProvider(p, cfg, target, s)
	}
}

func testProvider(p config.Paths, cfg config.AppConfig, name string, s term.Style) error {
	pr, ok := cfg.Providers[name]
	if !ok {
		return fmt.Errorf("unknown provider: %s", name)
	}
	key, err := providerDiagnosticKey(p, name, pr)
	if err != nil {
		return err
	}
	model := pr.EffectiveModel()
	if model == "" {
		return fmt.Errorf("%s has no configured model", name)
	}
	u, sample, err := providerSample(pr, model)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(sample)
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	setProviderHeaders(req, pr, key)
	fmt.Println(s.Section(fmt.Sprintf("POST %s  model=%s", u, model)))
	resp, err := upstreamHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Printf("HTTP %d\n%s\n", resp.StatusCode, snippet(string(body), 800))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		fmt.Println(s.Ok("Provider test passed"))
		return nil
	}
	return errors.New("provider test failed (401: check authentication; 404: check the model or endpoint)")
}

func upstreamHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{Proxy: nil}
	if raw := strings.TrimSpace(os.Getenv("ALKANET_PROXY")); raw != "" {
		if pu, err := url.Parse(raw); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	} else if raw := strings.TrimSpace(os.Getenv("CCMS_PROXY")); raw != "" {
		if pu, err := url.Parse(raw); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{
		Timeout: timeout, Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func fetchKeyCounts(p config.Paths) (map[string]int, error) {
	out, err := daemon.VaultCall(p, "", "counts")
	if err != nil {
		return nil, err
	}
	var m map[string]int
	if err := json.Unmarshal(out, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func fetchProviderKeys(p config.Paths, name string) ([]string, error) {
	out, err := daemon.VaultCall(p, "", "list", name)
	if err != nil {
		return nil, err
	}
	var keys []string
	if err := json.Unmarshal(out, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

func printRoutes(cfg config.AppConfig, s term.Style) {
	for _, t := range config.Tiers {
		r, ok := cfg.Routes[t]
		prov, mod := "-", "-"
		if ok {
			prov, mod = r.Provider, r.Model
		}
		fmt.Printf("    %s-> %s\n", s.Tier(fmt.Sprintf("%-8s", config.TierLabel(t))), s.Cyan(prov+"/"+mod))
	}
}

func sortedProviderNames(m map[string]config.Provider) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func maskKey(k string) string {
	r := []rune(k)
	if len(r) <= 10 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:6]) + "…" + string(r[len(r)-4:])
}

func snippet(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
