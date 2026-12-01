package cli

import (
	"errors"
	"fmt"
	"sort"
	"strconv"

	"charm.land/huh/v2"

	"github.com/Madokana127/alkanet/internal/config"
)

func templateLabel(template config.AgentTemplate) string {
	switch template {
	case config.TemplateCodex:
		return "Codex"
	case config.TemplateClaude:
		return "Claude Code"
	case config.TemplateAgy:
		return "Antigravity CLI (agy)"
	case config.TemplateGemini:
		return "Gemini CLI"
	default:
		return "Generic"
	}
}

func (w setupWizard) configureTemplate(cfg config.AppConfig, name string) (config.Agent, error) {
	profile, exists := cfg.Agents[name]
	current := profile.EffectiveTemplate(name)
	options := []huh.Option[string]{
		huh.NewOption("Generic — use any supported API protocol", string(config.TemplateGeneric)),
		huh.NewOption("Codex — Responses API and reasoning effort", string(config.TemplateCodex)),
		huh.NewOption("Claude Code — Messages API and tier routes", string(config.TemplateClaude)),
		huh.NewOption("Antigravity CLI (agy) — Gemini API key mode", string(config.TemplateAgy)),
	}
	if current == config.TemplateGemini {
		options = append(options, huh.NewOption("Gemini CLI — keep the existing launcher", string(current)))
	}
	selected, err := w.chooseInitial("Profile template for "+name, options, string(current))
	if err != nil {
		return config.Agent{}, err
	}
	profile.Template = config.AgentTemplate(selected)
	switch profile.Template {
	case config.TemplateClaude:
		effort := profile.Effort
		if effort == "" {
			effort = cfg.Effort
		}
		profile.Effort, err = w.chooseEffort("Claude Code effort", effort, "auto", "low", "medium", "high", "xhigh", "max")
	case config.TemplateCodex:
		profile.CodexReasoningEffort, err = w.chooseEffort("Codex reasoning effort", profile.CodexReasoningEffort, "", "minimal", "low", "medium", "high", "xhigh", "max")
	case config.TemplateAgy:
		initial := ""
		if profile.AgyContextWindow > 0 {
			initial = strconv.Itoa(profile.AgyContextWindow)
		}
		var value string
		value, err = w.input("agy context window", "Optional token limit for custom models. Leave blank for agy's default.", initial, false, func(s string) error {
			if s == "" {
				return nil
			}
			n, err := strconv.Atoi(s)
			if err != nil || n <= 0 {
				return errors.New("enter a positive number of tokens or leave it blank")
			}
			return nil
		})
		if err == nil {
			profile.AgyContextWindow, _ = strconv.Atoi(value)
		}
	}
	if err != nil || !exists {
		return profile, err
	}
	if previous := cfg.Agents[name]; previous.Template == profile.Template && previous.Effort == profile.Effort &&
		previous.CodexReasoningEffort == profile.CodexReasoningEffort && previous.AgyContextWindow == profile.AgyContextWindow {
		return profile, nil
	}
	err = config.Update(w.paths, func(latest *config.AppConfig) error {
		agent, ok := latest.Agents[name]
		if !ok {
			return fmt.Errorf("agent %s is no longer configured", name)
		}
		agent.Template, agent.Effort = profile.Template, profile.Effort
		agent.CodexReasoningEffort, agent.AgyContextWindow = profile.CodexReasoningEffort, profile.AgyContextWindow
		latest.Agents[name] = agent
		return nil
	})
	return profile, err
}

func (w setupWizard) chooseEffort(title, current string, levels ...string) (string, error) {
	options := make([]huh.Option[string], 0, len(levels))
	found := false
	for _, level := range levels {
		found = found || level == current
		label := level
		if level == "" {
			label = "Use client default"
		}
		options = append(options, huh.NewOption(label, level))
	}
	if !found && current != "" {
		options = append(options, huh.NewOption("Keep current ("+current+")", current))
	}
	return w.chooseInitial(title, options, current)
}

type setupTier struct {
	name     string
	previous config.Route
	occupied bool
}

func (w setupWizard) chooseClaudeTier(profile config.Agent, route config.Route) (setupTier, bool, error) {
	options := make([]huh.Option[string], 0, len(config.Tiers)+1)
	for _, tier := range config.Tiers {
		label := config.TierLabel(tier)
		if current, ok := profile.Routes[tier]; ok {
			label += " (" + current.Provider + "/" + current.Model + ")"
		}
		options = append(options, huh.NewOption(label, tier))
	}
	options = append(options, huh.NewOption("Additional model alias", ""))
	initial := profile.Default
	if !config.IsTier(initial) {
		initial = "sonnet"
	}
	name, err := w.chooseInitial("Assign the Claude Code route", options, initial)
	if err != nil || name == "" {
		return setupTier{}, err == nil, err
	}
	current, ok := profile.Routes[name]
	tier := setupTier{name: name, previous: current, occupied: ok}
	if !ok || current == route {
		return tier, true, nil
	}
	answer, err := w.choose("Replace the "+config.TierLabel(name)+" route?", []huh.Option[string]{
		huh.NewOption("Keep the current route", "keep"),
		huh.NewOption("Replace with "+route.Provider+"/"+route.Model, "replace"),
	})
	return tier, answer == "replace", err
}

func (w setupWizard) chooseDefaultRoute(name string, profile config.Agent) error {
	aliases := make([]string, 0, len(profile.Routes))
	for alias := range profile.Routes {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	options := make([]huh.Option[string], 0, len(aliases))
	for _, alias := range aliases {
		route := profile.Routes[alias]
		options = append(options, huh.NewOption("alkanet-"+alias+" → "+route.Provider+"/"+route.Model, alias))
	}
	selected, err := w.chooseInitial("Choose the default route", options, profile.Default)
	if err != nil || selected == profile.Default {
		return err
	}
	return config.Update(w.paths, func(cfg *config.AppConfig) error {
		current, ok := cfg.Agents[name]
		if !ok || current.Routes[selected] != profile.Routes[selected] {
			return errors.New("the route changed; reopen setup to choose it again")
		}
		current.Default = selected
		cfg.Agents[name] = current
		return nil
	})
}
