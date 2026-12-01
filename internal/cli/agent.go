package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"sort"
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
				printAgentEndpoints(cmd.OutOrStdout(), p, cfg.Listen, endpointName, profile)
				return nil
			})
		},
	}
	on := &cobra.Command{
		Use: "on", Short: "Connect Claude Code to its independent route",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return enableClaudeAgent(onName)
		},
	}
	off := &cobra.Command{
		Use: "off", Short: "Disconnect Claude Code and restore its settings",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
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
			active, err := url.Parse(settings.BaseURL(st))
			if err != nil || (active.Path != "/agents/"+offName && !(offName == "claude" && active.Path == "")) {
				return errors.New("Claude Code is linked to a different profile")
			}
			return restoreClaude(p)
		},
	}
	run := &cobra.Command{
		Use: "run", Short: "Launch a client; pass client arguments after --",
		Long:    "Launch a Codex, Antigravity CLI (agy), or legacy Gemini CLI profile. Put client arguments after --.",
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
		{on, &onName, "Connect Claude Code profile `name`"},
		{off, &offName, "Disconnect the linked Claude Code profile `name`"},
		{run, &runName, "Launch client for profile `name`"},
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
			defaultRoute := routeNameFromProvider(provider)
			if profile.EffectiveTemplate(name) == config.TemplateClaude {
				defaultRoute, profile.Effort = cfg.Default, cfg.Effort
			}
			profile.Default = defaultRoute
			profile.Routes = map[string]config.Route{defaultRoute: {}}
		}
		route := config.Route{Provider: provider, Model: model}
		for tier := range profile.Routes {
			profile.Routes[tier] = route
		}
		if profile.EffectiveTemplate(name) == config.TemplateClaude {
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
	Name           string               `json:"name"`
	Template       config.AgentTemplate `json:"template"`
	Executable     string               `json:"executable,omitempty"`
	Configured     bool                 `json:"configured"`
	SettingsLinked bool                 `json:"settings_linked"`
	URL            string               `json:"base_url"`
	LastSeen       string               `json:"last_seen,omitempty"`
	Protocol       string               `json:"protocol,omitempty"`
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
		profile, configured := agentProfile(cfg, name)
		template := profile.EffectiveTemplate(name)
		row := agentStatus{Name: name, Template: template, Configured: configured, URL: agentBase(cfg.Listen, name)}
		if executable := templateExecutable(template); executable != "" && name != "default" {
			row.Executable, _ = exec.LookPath(executable)
		}
		if template == config.TemplateClaude && name != "default" {
			row.SettingsLinked = claudeBase == row.URL || (name == "claude" && claudeBase == agentBase(cfg.Listen, "default"))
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

func enableClaudeAgent(name string) error {
	return withAgentConfig(func(p config.Paths, cfg config.AppConfig) error {
		if _, ok := cfg.Agents[name]; !ok {
			if name != "claude" {
				return fmt.Errorf("Claude Code profile %s is not configured", name)
			}
			if err := migrateAgent("default", "claude"); err != nil {
				return err
			}
			var err error
			cfg, err = config.Load(p)
			if err != nil {
				return err
			}
		}
		profile := cfg.Agents[name]
		if profile.EffectiveTemplate(name) != config.TemplateClaude {
			return errors.New("agent on requires a Claude Code profile; select the Claude Code template in aknt setup")
		}
		if err := ensureAgentRouter(p, cfg.Listen); err != nil {
			return err
		}
		token, err := settings.EnsureRouterToken(p)
		if err != nil {
			return err
		}
		if err := settings.Enable(p, agentBase(cfg.Listen, name), profile, token); err != nil {
			return err
		}
		fmt.Printf("Claude Code is connected to %s. Start a new session or run aknt agent off --agent %s to disconnect.\n", name, name)
		return nil
	})
}
