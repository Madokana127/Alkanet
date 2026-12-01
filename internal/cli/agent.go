package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Madokana127/alkanet/internal/config"
	"github.com/Madokana127/alkanet/internal/daemon"
	"github.com/Madokana127/alkanet/internal/settings"
)

func cmdAgent() *cobra.Command {
	var asJSON bool
	var useName, provider, model, from, to, endpointName, onName, offName, runName string
	root := &cobra.Command{
		Use:     "agent [<name> | command]",
		Short:   "Show agent dashboards or manage agent integrations",
		Long:    "Show the dashboard for an agent by name. Use -- before a name that matches a subcommand.",
		Example: "aknt agent claude\naknt agent codex",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
				if len(args) == 1 {
					return runAgentDashboard(cmd.OutOrStdout(), p, cfg, args[0])
				}
				return listAgents(p, cfg, false)
			})
		},
	}
	list := &cobra.Command{
		Use: "list", Short: "List installed, configured, and recently active agents",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
				return listAgents(p, cfg, asJSON)
			})
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "Write agent status as JSON")
	use := &cobra.Command{
		Use: "use", Short: "Switch an agent's routes to a provider",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return useAgent(useName, provider, model)
		},
	}
	use.Flags().StringVarP(&provider, "provider", "p", "", "Use provider `name`")
	use.Flags().StringVarP(&model, "model", "m", "", "Use model `id` instead of the provider default")
	_ = use.MarkFlagRequired("provider")
	migrate := &cobra.Command{
		Use: "migrate", Short: "Copy a route configuration to a new agent",
		Args:    cobra.NoArgs,
		Example: "aknt agent migrate --from default --to codex",
		RunE: func(cmd *cobra.Command, args []string) error {
			return migrateAgent(from, to)
		},
	}
	migrate.Flags().StringVar(&from, "from", "", "Copy from agent `name`, or use default for global routes")
	migrate.Flags().StringVar(&to, "to", "", "Copy to new agent `name`")
	_ = migrate.MarkFlagRequired("from")
	_ = migrate.MarkFlagRequired("to")
	endpoint := &cobra.Command{
		Use: "endpoint", Short: "Show an agent's API URLs and local token file",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
				profile, ok := agentProfile(cfg, endpointName)
				if !ok {
					return fmt.Errorf("agent %s is not configured", endpointName)
				}
				base := agentBase(cfg.Listen, endpointName)
				fmt.Printf("Anthropic Base URL        %s\n", base)
				fmt.Printf("OpenAI Base URL           %s/v1\n", base)
				fmt.Printf("OpenAI Chat Completions   %s/v1/chat/completions\n", base)
				fmt.Printf("OpenAI Responses          %s/v1/responses\n", base)
				fmt.Printf("Gemini Base URL           %s\n", base)
				fmt.Printf("Gemini generateContent    %s/v1beta/models/alkanet-%s:generateContent\n", base, profile.Default)
				fmt.Printf("Default Model             alkanet-%s\nLocal Token File          %s\n", profile.Default, p.RouterToken)
				return nil
			})
		},
	}
	on := &cobra.Command{
		Use: "on", Short: "Connect Claude Code to its independent route",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if onName != "claude" {
				return errors.New("agent on only supports --agent claude; use agent run for Codex or Gemini")
			}
			return enableClaudeAgent()
		},
	}
	off := &cobra.Command{
		Use: "off", Short: "Disconnect Claude Code and restore its settings",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if offName != "claude" {
				return errors.New("agent off only supports --agent claude")
			}
			p, err := config.LoadPaths()
			if err != nil {
				return err
			}
			st, err := settings.Read(p.Settings)
			if err != nil {
				return err
			}
			if !settings.UsesRouter(st) {
				fmt.Println("Claude Code is not connected to Alkanet.")
				return nil
			}
			return restoreClaude(p)
		},
	}
	run := &cobra.Command{
		Use: "run", Short: "Launch a client; pass client arguments after --",
		Long:    "Launch Codex or Gemini through its independent route. Put client arguments after --.",
		Example: `aknt agent run --agent codex -- exec "Say hello"`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 && cmd.ArgsLenAtDash() != 0 {
				return errors.New("put client arguments after --")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
				return runAgent(p, cfg, runName, args)
			})
		},
	}
	for _, entry := range []struct {
		cmd  *cobra.Command
		name *string
		help string
	}{
		{use, &useName, "Switch routes for agent `name`"},
		{endpoint, &endpointName, "Show endpoints for agent `name`, or default"},
		{on, &onName, "Connect agent `name`: claude"},
		{off, &offName, "Disconnect agent `name`: claude"},
		{run, &runName, "Launch agent `name`: codex or gemini"},
	} {
		entry.cmd.Flags().StringVarP(entry.name, "agent", "a", "", entry.help)
		_ = entry.cmd.MarkFlagRequired("agent")
	}
	root.AddCommand(list, use, migrate, endpoint, on, off, run)
	return root
}

func withAgentConfig(run func(config.Paths, config.AppConfig) error) error {
	p, err := config.LoadPaths()
	if err != nil {
		return err
	}
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}
	return run(p, cfg)
}

func agentProfile(cfg config.AppConfig, name string) (config.Agent, bool) {
	if name == "default" {
		_, ok := cfg.Routes[cfg.Default]
		return config.Agent{Default: cfg.Default, Effort: cfg.Effort, Routes: cfg.Routes}, ok
	}
	profile, ok := cfg.Agents[name]
	return profile, ok
}

func agentBase(listen, name string) string {
	base := "http://" + listen
	if name != "default" {
		base += "/agents/" + name
	}
	return base
}

func useAgent(name, provider, requestedModel string) error {
	if name == "default" || !config.ValidRouteName(name) {
		return fmt.Errorf("invalid agent name %q; use aknt use for global routes", name)
	}
	p, err := config.LoadPaths()
	if err != nil {
		return err
	}
	err = config.Update(p, func(cfg *config.AppConfig) error {
		model, err := providerModel(*cfg, provider, requestedModel)
		if err != nil {
			return err
		}
		profile, ok := cfg.Agents[name]
		if !ok {
			profile = config.Agent{Default: cfg.Default, Effort: cfg.Effort, Routes: map[string]config.Route{cfg.Default: {}}}
		}
		route := config.Route{Provider: provider, Model: model}
		for tier := range profile.Routes {
			profile.Routes[tier] = route
		}
		if name == "claude" {
			for _, tier := range config.Tiers {
				profile.Routes[tier] = route
			}
		}
		cfg.Agents[name] = profile
		return nil
	})
	if err == nil {
		fmt.Printf("Updated routes for %s.\n", name)
	}
	return err
}

func migrateAgent(from, to string) error {
	if from == to || to == "default" || !config.ValidRouteName(to) {
		return errors.New("--to must specify a different agent; default can only be used as a source")
	}
	p, err := config.LoadPaths()
	if err != nil {
		return err
	}
	err = config.Update(p, func(cfg *config.AppConfig) error {
		if _, exists := cfg.Agents[to]; exists {
			return fmt.Errorf("agent %s already has an independent configuration", to)
		}
		source, ok := agentProfile(*cfg, from)
		if !ok {
			return fmt.Errorf("source %s has no routes to copy", from)
		}
		routes := make(map[string]config.Route, len(source.Routes))
		for name, route := range source.Routes {
			routes[name] = route
		}
		cfg.Agents[to] = config.Agent{Default: source.Default, Effort: source.Effort, Routes: routes}
		return nil
	})
	if err == nil {
		fmt.Printf("Copied routes from %s to %s.\n", from, to)
	}
	return err
}

type agentStatus struct {
	Name           string `json:"name"`
	Executable     string `json:"executable,omitempty"`
	Configured     bool   `json:"configured"`
	SettingsLinked bool   `json:"settings_linked"`
	URL            string `json:"base_url"`
	LastSeen       string `json:"last_seen,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
}

func agentStatuses(p config.Paths, cfg config.AppConfig, health map[string]any) []agentStatus {
	names := []string{"default", "claude", "codex", "gemini"}
	for name := range cfg.Agents {
		switch name {
		case "claude", "codex", "gemini":
		default:
			names = append(names, name)
		}
	}
	sort.Strings(names)
	activity, _ := health["agent_activity"].(map[string]any)
	claudeSettings, _ := settings.Read(p.Settings)
	claudeBase := settings.BaseURL(claudeSettings)
	rows := make([]agentStatus, 0, len(names))
	for _, name := range names {
		_, configured := agentProfile(cfg, name)
		row := agentStatus{Name: name, Configured: configured, URL: agentBase(cfg.Listen, name)}
		if name == "claude" || name == "codex" || name == "gemini" {
			row.Executable, _ = exec.LookPath(name)
		}
		if name == "claude" {
			row.SettingsLinked = claudeBase == row.URL || claudeBase == agentBase(cfg.Listen, "default")
			if row.SettingsLinked {
				row.URL = claudeBase
			}
		}
		if seen, ok := activity[name].(map[string]any); ok {
			row.LastSeen, _ = seen["last_seen"].(string)
			row.Protocol, _ = seen["protocol"].(string)
		}
		rows = append(rows, row)
	}
	return rows
}

func listAgents(p config.Paths, cfg config.AppConfig, asJSON bool) error {
	health, _ := daemon.Health(cfg.Listen)
	rows := agentStatuses(p, cfg, health)
	if asJSON {
		out, err := json.MarshalIndent(rows, "", "  ")
		if err == nil {
			fmt.Println(string(out))
		}
		return err
	}
	fmt.Printf("%-14s %-7s %-12s %-9s %s\n", "AGENT", "IN PATH", "INDEPENDENT", "LINKED", "LAST SEEN (current daemon)")
	for _, row := range rows {
		seen := row.LastSeen
		if seen == "" {
			seen = "—"
		}
		configured := fmt.Sprint(row.Configured)
		if row.Name == "default" {
			configured = "global"
		}
		fmt.Printf("%-14s %-7t %-12s %-9t %s %s\n", row.Name, row.Executable != "", configured, row.SettingsLinked, seen, row.Protocol)
	}
	return nil
}

func ensureAgentRouter(p config.Paths, listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("listen must use a loopback address: %s", listen)
	}
	if health, _ := daemon.Health(listen); daemon.IsHealthy(health) {
		if _, supported := health["agent_activity"]; !supported {
			return errors.New("the running daemon does not support agent routes; run aknt router restart with the new build")
		}
		return nil
	}
	if err := daemon.Spawn(p); err != nil {
		return err
	}
	if !daemon.WaitAlive(listen, 8*time.Second) {
		return fmt.Errorf("router failed to start; see aknt router logs (%s)", p.Log)
	}
	return nil
}

func enableClaudeAgent() error {
	return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
		if _, ok := cfg.Agents["claude"]; !ok {
			if err := migrateAgent("default", "claude"); err != nil {
				return err
			}
			var err error
			cfg, err = config.Load(p)
			if err != nil {
				return err
			}
		}
		if err := ensureAgentRouter(p, cfg.Listen); err != nil {
			return err
		}
		token, err := settings.EnsureRouterToken(p)
		if err != nil {
			return err
		}
		profile := cfg.Agents["claude"]
		if err := settings.Enable(p, agentBase(cfg.Listen, "claude"), profile.Effort, profile.Default, token); err != nil {
			return err
		}
		fmt.Println("Claude Code is connected to its independent route. Start a new session or run aknt agent off --agent claude to disconnect.")
		return nil
	})
}

func runAgent(p config.Paths, cfg config.AppConfig, name string, args []string) error {
	if name != "codex" && name != "gemini" {
		return errors.New("agent run supports codex and gemini; use agent endpoint for other clients")
	}
	profile, ok := agentProfile(cfg, name)
	if !ok {
		return fmt.Errorf("%s is not configured; run aknt agent migrate --from default --to %s or aknt agent use --agent %s --provider <name>", name, name, name)
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	if err := ensureAgentRouter(p, cfg.Listen); err != nil {
		return err
	}
	token, err := settings.EnsureRouterToken(p)
	if err != nil {
		return err
	}
	base := agentBase(cfg.Listen, name)
	model := "alkanet-" + profile.Default
	var cmd *exec.Cmd
	noProxy := strings.Trim(os.Getenv("NO_PROXY")+",localhost,127.0.0.1,::1", ",")
	env := append(os.Environ(), "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	if name == "codex" {
		overrides := []string{
			"-c", `model_provider="alkanet"`,
			"-c", `model="` + model + `"`,
			"-c", `model_providers.alkanet.name="Alkanet"`,
			"-c", `model_providers.alkanet.base_url="` + base + `/v1"`,
			"-c", `model_providers.alkanet.wire_api="responses"`,
			"-c", `model_providers.alkanet.env_key="ALKANET_ROUTER_TOKEN"`,
			"-c", `model_providers.alkanet.supports_websockets=false`,
			"-c", `web_search="disabled"`,
		}
		cmd = exec.Command(bin, append(overrides, args...)...)
		env = append(env, "ALKANET_ROUTER_TOKEN="+token)
	} else {
		cmd = exec.Command(bin, args...)
		env = append(env,
			"GOOGLE_GEMINI_BASE_URL="+base, "GEMINI_API_KEY="+token, "GOOGLE_API_KEY="+token,
			"GOOGLE_GENAI_USE_GCA=false", "GOOGLE_GENAI_USE_VERTEXAI=false", "GEMINI_MODEL="+model,
		)
	}
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
