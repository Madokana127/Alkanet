package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/Madokana127/alkanet/internal/config"
	"github.com/Madokana127/alkanet/internal/daemon"
	"github.com/Madokana127/alkanet/internal/term"
)

func runDashboard(out io.Writer, p config.Paths) error {
	cfg, err := config.Load(p)
	if err != nil {
		return err
	}

	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	shown := false
	for _, row := range agentStatuses(p, cfg, nil) {
		connected := row.Configured
		if row.Template == config.TemplateClaude {
			connected = row.SettingsLinked
		}
		if row.Name == "default" || !connected {
			continue
		}
		if !shown {
			fmt.Fprintln(table, "AGENT\tPROVIDERS")
			shown = true
		}
		_, profile := dashboardProfile(cfg, row)
		fmt.Fprintf(table, "%s\t%s\n", row.Name, routeProviders(profile.Routes))
	}
	if !shown {
		_, err := fmt.Fprintln(out, "No agents connected.")
		return err
	}
	return table.Flush()
}

func runAgentDashboard(out io.Writer, p config.Paths, cfg config.AppConfig, name string) error {
	health, _ := daemon.Health(cfg.Listen)
	for _, row := range agentStatuses(p, cfg, health) {
		if row.Name == name {
			printAgentDashboard(out, p, cfg, row)
			return nil
		}
	}
	return fmt.Errorf("unknown agent %q; run aknt agent list", name)
}

func printAgentDashboard(out io.Writer, p config.Paths, cfg config.AppConfig, row agentStatus) {
	profileName, profile := dashboardProfile(cfg, row)
	title, endpoint, protocol := row.Name, agentBase(cfg.Listen, profileName), protocolLabel(row.Protocol)
	switch row.Template {
	case config.TemplateClaude:
		if row.Name == "default" {
			break
		}
		title, protocol = "Claude Code", "Anthropic Messages"
	case config.TemplateCodex:
		title, protocol = "Codex", "OpenAI Responses"
		endpoint += "/v1"
	case config.TemplateGemini:
		title, protocol = "Gemini CLI", "Gemini"
	case config.TemplateAgy:
		title, protocol = "Antigravity CLI (agy)", "Gemini"
	}

	style := term.DetectOutput(out)
	fmt.Fprintln(out, style.Bold(title))
	fmt.Fprintf(out, "Profile: %s\n", row.Name)
	fmt.Fprintf(out, "Providers: %s\n", routeProviders(profile.Routes))
	fmt.Fprintf(out, "Base URL: %s\n", endpoint)
	if protocol != "" {
		fmt.Fprintf(out, "Protocol: %s\n", protocol)
	}
	if row.LastSeen != "" {
		fmt.Fprintf(out, "Last Seen: %s\n", row.LastSeen)
	}
	if row.Template == config.TemplateClaude && row.Name != "default" {
		connection := "Not linked"
		if row.SettingsLinked {
			connection = "Linked"
		}
		fmt.Fprintf(out, "Connection: %s\nSettings: %s\n", connection, p.Settings)
		if len(profile.Routes) != 0 {
			fmt.Fprintf(out, "Default Tier: %s\nEffort: %s\n", config.TierLabel(profile.Default), profile.Effort)
			fmt.Fprintln(out, style.Bold("Tier Routes"))
			printRoutes(out, profile.Routes, style)
		}
		return
	}

	if templateExecutable(row.Template) != "" && row.Name != "default" {
		client := row.Executable
		if client == "" {
			client = "Not found on PATH"
		}
		fmt.Fprintf(out, "Client: %s\n", client)
	}
	if route, ok := profile.Routes[profile.Default]; ok {
		fmt.Fprintf(out, "Default Model: %s/%s\n", route.Provider, route.Model)
	}
	switch row.Template {
	case config.TemplateCodex:
		effort := profile.CodexReasoningEffort
		if effort == "" {
			effort = "Client default"
		}
		fmt.Fprintf(out, "Reasoning Effort: %s\n", effort)
	case config.TemplateAgy:
		fmt.Fprintln(out, "Authentication: Gemini API key (per session)")
		if profile.AgyContextWindow > 0 {
			fmt.Fprintf(out, "Context Window: %d tokens\n", profile.AgyContextWindow)
		}
	}
}

func dashboardProfile(cfg config.AppConfig, row agentStatus) (string, config.Agent) {
	name := row.Name
	if name == "claude" && (row.URL == agentBase(cfg.Listen, "default") || !row.SettingsLinked && !row.Configured) {
		name = "default"
	}
	profile, _ := agentProfile(cfg, name)
	return name, profile
}

func routeProviders(routes map[string]config.Route) string {
	names := make(map[string]struct{})
	for _, route := range routes {
		if route.Provider != "" {
			names[route.Provider] = struct{}{}
		}
	}
	if len(names) == 0 {
		return "None"
	}
	providers := make([]string, 0, len(names))
	for name := range names {
		providers = append(providers, name)
	}
	sort.Strings(providers)
	return strings.Join(providers, ", ")
}

func protocolLabel(protocol string) string {
	switch protocol {
	case "anthropic":
		return "Anthropic Messages"
	case "openai_chat":
		return "OpenAI Chat Completions"
	case "openai_responses":
		return "OpenAI Responses"
	case "gemini":
		return "Gemini"
	default:
		return protocol
	}
}
