package cli

import (
	"errors"
	"net/url"
	"strings"
	"unicode"

	"charm.land/huh/v2"

	"github.com/Madokana127/alkanet/internal/config"
)

func (w setupWizard) existingProvider(cfg config.AppConfig) (setupProvider, error) {
	var options []huh.Option[string]
	for _, name := range sortedProviderNames(cfg.Providers) {
		provider := cfg.Providers[name]
		label := name
		if provider.Label != "" && provider.Label != name {
			label += " — " + provider.Label
		}
		options = append(options, huh.NewOption(label+" ["+protocolLabel(provider.EffectiveProtocol())+"]", name))
	}
	options = append(options, huh.NewOption("Back", ""))
	name, err := w.choose("Select an existing provider", options)
	return setupProvider{name: name, config: cfg.Providers[name]}, err
}

func (w setupWizard) newProvider(cfg config.AppConfig) (setupProvider, error) {
	provider, err := w.customProvider()
	if err != nil || provider.Protocol == "" {
		return setupProvider{}, err
	}
	name, err := w.input("Provider name", "Choose a unique name. Existing providers are not overwritten.", "", false, func(s string) error {
		if !config.ValidRouteName(s) {
			return errors.New("use 1–64 lowercase letters, digits, hyphens or underscores")
		}
		if _, exists := cfg.Providers[s]; exists {
			return errors.New("that provider already exists; choose an unused name")
		}
		return nil
	})
	if err != nil {
		return setupProvider{}, err
	}
	urlType, err := w.choose("Which URL does the provider give you?", []huh.Option[string]{
		huh.NewOption("Base URL (Alkanet adds the protocol path)", "base"),
		huh.NewOption("Full inference URL (use the path exactly as entered)", "full"),
	})
	if err != nil {
		return setupProvider{}, err
	}
	if urlType == "full" {
		provider.Endpoint, err = w.input("Full inference URL", "Gemini URLs can use {model} and {action} placeholders.", "", false, validateSetupURL)
	} else {
		provider.BaseURL, err = w.input("Provider base URL", "For example, https://api.example.com/v1.", "", false, validateSetupURL)
	}
	return setupProvider{name: name, config: provider, create: true}, err
}

func (w setupWizard) customProvider() (config.Provider, error) {
	protocols := []huh.Option[string]{
		huh.NewOption("OpenAI Chat Completions", "openai_chat"),
		huh.NewOption("OpenAI Responses", "openai_responses"),
		huh.NewOption("Anthropic Messages", "anthropic"),
		huh.NewOption("Gemini", "gemini"),
		huh.NewOption("Back", ""),
	}
	protocol, err := w.choose("Select the upstream protocol", protocols)
	if err != nil || protocol == "" {
		return config.Provider{}, err
	}
	standardAuth := config.Provider{Protocol: protocol}.EffectiveAuth()
	if protocol == "anthropic" {
		standardAuth = "x-api-key"
	}
	auth := []huh.Option[string]{huh.NewOption("Standard for this protocol ("+standardAuth+")", standardAuth)}
	for _, method := range []string{"bearer", "x-api-key", "api-key", "x-goog-api-key", "none"} {
		if method != standardAuth {
			auth = append(auth, huh.NewOption(method, method))
		}
	}
	method, err := w.choose("Select the upstream authentication method", auth)
	return config.Provider{Protocol: protocol, Auth: method}, err
}

func (w setupWizard) providerKey(selected setupProvider) (string, error) {
	if selected.config.EffectiveAuth() == "none" {
		return "", nil
	}
	skip := "Use saved keys or skip for now"
	if selected.create {
		skip = "Skip for now"
	}
	action, err := w.choose("API key for "+selected.name, []huh.Option[string]{
		huh.NewOption(skip, "skip"),
		huh.NewOption("Add an API key to the encrypted vault", "add"),
	})
	if err != nil || action == "skip" {
		return "", err
	}
	return w.input("API key", "Input is hidden.", "", true, func(s string) error {
		if s == "" || strings.ContainsRune(s, ',') || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
			return errors.New("enter one API key without spaces or commas")
		}
		return nil
	})
}

func validateSetupURL(value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("enter a valid HTTP(S) URL without credentials or a fragment")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return errors.New("enter a URL with valid query parameters")
	}
	for name := range query {
		switch strings.ToLower(name) {
		case "key", "api_key", "api-key", "apikey", "access_token", "token":
			return errors.New("remove credentials from the URL; add the key to the vault instead")
		}
	}
	return nil
}
