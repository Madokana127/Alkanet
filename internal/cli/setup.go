package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"charm.land/huh/v2"
	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/Madokana127/alkanet/internal/config"
	"github.com/Madokana127/alkanet/internal/daemon"
	"github.com/Madokana127/alkanet/internal/term"
)

func cmdSetup() *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Interactively link providers to an agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, inOK := cmd.InOrStdin().(*os.File)
			out, outOK := cmd.OutOrStdout().(*os.File)
			if !inOK || !outOK || !xterm.IsTerminal(in.Fd()) || !xterm.IsTerminal(out.Fd()) {
				return errors.New("aknt setup requires an interactive terminal")
			}
			paths, err := config.LoadPaths()
			if err != nil {
				return err
			}
			wizard := setupWizard{ctx: cmd.Context(), in: in, out: out, paths: paths, style: term.DetectOutput(out)}
			return wizard.run()
		},
	}
}

type setupWizard struct {
	ctx   context.Context
	in    io.Reader
	out   io.Writer
	paths config.Paths
	style term.Style
}

type setupProvider struct {
	name   string
	config config.Provider
	create bool
}

func (w setupWizard) run() error {
	fmt.Fprintln(w.out, w.style.Bold("Alkanet Setup"))
	fmt.Fprintln(w.out, "Use ↑/↓ to move, Enter to confirm, and Ctrl+C to exit.")
	err := w.linkProviders()
	if errors.Is(err, huh.ErrUserAborted) {
		fmt.Fprintln(w.out, "Setup stopped. Completed links are saved.")
		return nil
	}
	return err
}

func (w setupWizard) linkProviders() error {
	cfg, err := config.Load(w.paths)
	if err != nil {
		return err
	}
	agent, err := w.selectAgent(cfg)
	if err != nil {
		return err
	}
	template, err := w.configureTemplate(cfg, agent)
	if err != nil {
		return err
	}

	for {
		cfg, err = config.Load(w.paths)
		if err != nil {
			return err
		}
		title := "Link a provider to " + agent
		profile, configured := cfg.Agents[agent]
		if configured {
			title = "Link another provider to " + agent + "?"
		} else {
			profile = template
		}
		var actions []huh.Option[string]
		if len(cfg.Providers) > 0 {
			actions = append(actions, huh.NewOption("Link an existing provider", "existing"))
		}
		actions = append(actions, huh.NewOption("Add a new provider", "new"))
		if configured && len(profile.Routes) > 1 {
			actions = append(actions, huh.NewOption("Choose the default route", "default"))
		}
		actions = append(actions, huh.NewOption("Finish setup", "done"))
		action, err := w.choose(title, actions)
		if err != nil {
			return err
		}
		if action == "done" {
			w.printSummary(cfg, agent)
			return nil
		}
		if action == "default" {
			if err := w.chooseDefaultRoute(agent, profile); err != nil {
				return err
			}
			continue
		}

		var selected setupProvider
		if action == "new" {
			selected, err = w.newProvider(cfg)
		} else {
			selected, err = w.existingProvider(cfg)
		}
		if err != nil {
			return err
		}
		if selected.name == "" {
			continue // Back from the provider picker.
		}
		model, err := w.input("Model ID for "+selected.name, "Use the model identifier accepted by this provider.", selected.config.EffectiveModel(), false, func(s string) error {
			if s == "" {
				return errors.New("enter a model ID")
			}
			return nil
		})
		if err != nil {
			return err
		}
		var tier setupTier
		if profile.EffectiveTemplate(agent) == config.TemplateClaude {
			var assign bool
			tier, assign, err = w.chooseClaudeTier(profile, config.Route{Provider: selected.name, Model: model})
			if err != nil {
				return err
			}
			if !assign {
				continue
			}
		}
		key, err := w.providerKey(selected)
		if err != nil {
			return err
		}
		alias, err := linkSetupProvider(w.paths, agent, profile, selected, model, key != "", tier)
		if err != nil {
			return err
		}
		if key != "" {
			if _, err := daemon.VaultCall(w.paths, key, "add", selected.name, "--stdin"); err != nil {
				fmt.Fprintln(w.out, w.style.Warn(fmt.Sprintf("Route saved, but the API key could not be stored: %v", err)))
				fmt.Fprintf(w.out, "Retry by linking %s again, or use aknt key add --provider %s --stdin.\n", selected.name, selected.name)
			}
		}
		fmt.Fprintln(w.out, w.style.Ok(fmt.Sprintf("Linked %s/%s as alkanet-%s.", selected.name, model, alias)))
	}
}

func (w setupWizard) selectAgent(cfg config.AppConfig) (string, error) {
	names := make([]string, 0, len(cfg.Agents))
	for name := range cfg.Agents {
		names = append(names, name)
	}
	sort.Strings(names)
	options := []huh.Option[string]{huh.NewOption("Create a new agent", "")}
	for _, name := range names {
		options = append(options, huh.NewOption(name, name))
	}
	agent, err := w.choose("Select an agent", options)
	if err != nil || agent != "" {
		return agent, err
	}
	return w.input("Agent name", "Any name for this route profile, for example workbench.", "", false, func(name string) error {
		if name == "default" || !config.ValidRouteName(name) {
			return errors.New("use 1–64 lowercase letters, digits, hyphens or underscores; default is reserved")
		}
		if _, exists := cfg.Agents[name]; exists {
			return errors.New("that agent already exists; choose an unused name")
		}
		return nil
	})
}

func (w setupWizard) choose(title string, options []huh.Option[string]) (string, error) {
	return w.chooseInitial(title, options, options[0].Value)
}

func (w setupWizard) chooseInitial(title string, options []huh.Option[string], initial string) (string, error) {
	value := initial
	field := huh.NewSelect[string]().Title(title).Options(options...).Value(&value).Height(min(len(options)+2, 12))
	err := w.form(field)
	return value, err
}

func (w setupWizard) input(title, description, initial string, secret bool, validate func(string) error) (string, error) {
	value := initial
	field := huh.NewInput().Title(title).Description(description).Value(&value).
		Validate(func(s string) error { return validate(strings.TrimSpace(s)) })
	if secret {
		field.EchoMode(huh.EchoModePassword)
	}
	err := w.form(field)
	return strings.TrimSpace(value), err
}

func (w setupWizard) form(field huh.Field) error {
	theme := huh.ThemeBase16
	if os.Getenv("NO_COLOR") != "" {
		theme = huh.ThemeBase
	}
	return huh.NewForm(huh.NewGroup(field)).WithInput(w.in).WithOutput(w.out).WithTheme(huh.ThemeFunc(theme)).RunWithContext(w.ctx)
}

func (w setupWizard) printSummary(cfg config.AppConfig, agent string) {
	profile, ok := cfg.Agents[agent]
	if !ok {
		fmt.Fprintln(w.out, "No providers linked.")
		return
	}
	aliases := make([]string, 0, len(profile.Routes))
	for alias := range profile.Routes {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	fmt.Fprintf(w.out, "\n%s\n", w.style.Bold("Setup complete: "+agent))
	fmt.Fprintf(w.out, "Template: %s\n", templateLabel(profile.EffectiveTemplate(agent)))
	fmt.Fprintf(w.out, "Base URL: %s\n", agentBase(cfg.Listen, agent))
	for _, alias := range aliases {
		route := profile.Routes[alias]
		suffix := ""
		if alias == profile.Default {
			suffix = " (default)"
		}
		fmt.Fprintf(w.out, "  alkanet-%s -> %s/%s%s\n", alias, route.Provider, route.Model, suffix)
	}
	switch profile.EffectiveTemplate(agent) {
	case config.TemplateClaude:
		fmt.Fprintf(w.out, "To connect Claude Code: aknt agent on --agent %s\n", agent)
	case config.TemplateCodex, config.TemplateAgy, config.TemplateGemini:
		fmt.Fprintf(w.out, "To launch the client: aknt agent run --agent %s\n", agent)
	default:
		fmt.Fprintln(w.out, "To start the router: aknt router start")
	}
	fmt.Fprintf(w.out, "For client URLs and the local token file: aknt agent endpoint --agent %s\n", agent)
}

func linkSetupProvider(paths config.Paths, agent string, selectedProfile config.Agent, selected setupProvider, model string, addKey bool, tier setupTier) (string, error) {
	var alias string
	err := config.Update(paths, func(cfg *config.AppConfig) error {
		provider, exists := cfg.Providers[selected.name]
		if selected.create {
			if exists {
				return fmt.Errorf("provider %s already exists; rerun setup and select it as an existing provider", selected.name)
			}
			provider = selected.config
			provider.DefaultModel = model
		} else if !exists {
			return fmt.Errorf("provider %s is no longer configured", selected.name)
		} else if provider.BaseURL != selected.config.BaseURL || provider.Endpoint != selected.config.Endpoint ||
			provider.EffectiveProtocol() != selected.config.EffectiveProtocol() || provider.EffectiveAuth() != selected.config.EffectiveAuth() {
			return fmt.Errorf("connection settings for %s changed; rerun setup to review them", selected.name)
		}
		if (selected.create || addKey) && provider.EffectiveAuth() != "none" && provider.KeyEnv == "" && provider.KeyEnvPool == "" {
			provider.KeyEnvPool = unusedSetupKeyPool(cfg.Providers, selected.name)
		}
		cfg.Providers[selected.name] = provider

		profile, ok := cfg.Agents[agent]
		if !ok {
			profile = selectedProfile
			profile.Routes = make(map[string]config.Route)
		} else if profile.EffectiveTemplate(agent) != selectedProfile.EffectiveTemplate(agent) {
			return errors.New("the agent template changed; reopen setup to link the provider")
		}
		route := config.Route{Provider: selected.name, Model: model}
		alias = setupRouteAlias(profile, route)
		if tier.name != "" {
			current, exists := profile.Routes[tier.name]
			if exists != tier.occupied || current != tier.previous {
				return errors.New("the Claude Code tier changed; reopen setup to link the provider")
			}
			alias = tier.name
		}
		profile.Routes[alias] = route
		if !ok {
			profile.Default = alias
		}
		cfg.Agents[agent] = profile
		return nil
	})
	return alias, err
}

func setupRouteAlias(profile config.Agent, route config.Route) string {
	if profile.Routes[profile.Default] == route {
		return profile.Default
	}
	existing := ""
	for alias, current := range profile.Routes {
		if current == route && (existing == "" || alias < existing) {
			existing = alias
		}
	}
	if existing != "" {
		return existing
	}

	base := routeNameFromProvider(route.Provider)
	if profile.Template == config.TemplateClaude && config.IsTier(base) {
		base += "-model"
	}
	alias := base
	for i := 2; ; i++ {
		if _, taken := profile.Routes[alias]; !taken {
			return alias
		}
		suffix := "-" + strconv.Itoa(i)
		alias = base[:min(len(base), 64-len(suffix))] + suffix
	}
}

func routeNameFromProvider(name string) string {
	name = strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(name)), "-")
	if name == "" {
		return "provider"
	}
	return name[:min(len(name), 64)]
}

func unusedSetupKeyPool(providers map[string]config.Provider, name string) string {
	base := "ALKANET_" + strings.ToUpper(strings.ReplaceAll(routeNameFromProvider(name), "-", "_"))
	used := make(map[string]bool)
	for _, provider := range providers {
		used[strings.ToUpper(provider.KeyEnv)] = true
		pool := provider.KeyEnvPool
		if pool == "" && provider.KeyEnv != "" {
			pool = strings.TrimSuffix(provider.KeyEnv, "_KEY") + "_KEYS"
		}
		used[strings.ToUpper(pool)] = true
	}
	pool := base + "_KEYS"
	for i := 2; used[pool]; i++ {
		pool = base + "_" + strconv.Itoa(i) + "_KEYS"
	}
	return pool
}
