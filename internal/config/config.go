package config

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

//go:embed default.toml
var DefaultTOML string

var Tiers = []string{"fable", "opus", "sonnet", "haiku", "subagent"}

func TierLabel(t string) string {
	switch t {
	case "fable":
		return "Fable"
	case "opus":
		return "Opus"
	case "sonnet":
		return "Sonnet"
	case "haiku":
		return "Haiku"
	case "subagent":
		return "subagent"
	default:
		return t
	}
}

func IsTier(t string) bool {
	for _, x := range Tiers {
		if x == t {
			return true
		}
	}
	return false
}

type Paths struct {
	Home             string
	Config           string
	Routes           string
	Providers        string
	KeysEnv          string
	KeysEnc          string
	Keyfile          string
	Stats            string
	Log              string
	PID              string
	RouterToken      string
	Settings         string
	SettingsPrevious string
}

func LoadPaths() (Paths, error) {
	home := envPath("ALKANET_HOME")
	if home == "" {
		home = envPath("CCMS_HOME")
	}
	if home == "" {
		hd, err := homeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("cannot determine the home directory; set ALKANET_HOME, HOME, or USERPROFILE")
		}
		home = filepath.Join(hd, ".config", "alkanet")
	}

	settings := envPath("CLAUDE_SETTINGS")
	if settings == "" {
		if dir := envPath("CLAUDE_CONFIG_DIR"); dir != "" {
			settings = filepath.Join(dir, "settings.json")
		}
	}
	if settings == "" {
		hd, err := homeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("cannot locate Claude Code settings; set CLAUDE_SETTINGS, CLAUDE_CONFIG_DIR, HOME, or USERPROFILE")
		}
		settings = filepath.Join(hd, ".claude", "settings.json")
	}

	return Paths{
		Home:             home,
		Config:           filepath.Join(home, "config.toml"),
		Routes:           filepath.Join(home, "routes.json"),
		Providers:        filepath.Join(home, "providers.json"),
		KeysEnv:          filepath.Join(home, "keys.env"),
		KeysEnc:          filepath.Join(home, "keys.enc"),
		Keyfile:          filepath.Join(home, "keystore.key"),
		Stats:            filepath.Join(home, "stats.json"),
		Log:              filepath.Join(home, "router.log"),
		PID:              filepath.Join(home, "router.pid"),
		RouterToken:      filepath.Join(home, "router.token"),
		Settings:         settings,
		SettingsPrevious: filepath.Join(home, "settings.previous.json"),
	}, nil
}

func (p Paths) EnsureHome() error {
	if err := os.MkdirAll(p.Home, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(p.Home, 0o700)
	return nil
}

func homeDir() (string, error) {
	for _, k := range []string{"HOME", "USERPROFILE"} {
		if v := envPath(k); v != "" {
			return v, nil
		}
	}
	return "", errors.New("no home")
}

func envPath(k string) string {
	return strings.TrimSpace(os.Getenv(k))
}

type Route struct {
	Provider string `toml:"provider" json:"provider"`
	Model    string `toml:"model" json:"model"`
}

type Retry struct {
	Attempts          uint32   `toml:"attempts" json:"attempts"`
	BackoffMs         uint64   `toml:"backoff_ms" json:"backoff_ms"`
	ResponseTimeoutMs uint64   `toml:"response_timeout_ms" json:"response_timeout_ms"`
	ConnectTimeoutMs  uint64   `toml:"connect_timeout_ms" json:"connect_timeout_ms"`
	RetryOn           []uint16 `toml:"retry_on" json:"retry_on"`
}

type Provider struct {
	Label        string   `toml:"label,omitempty" json:"label,omitempty"`
	BaseURL      string   `toml:"base_url,omitempty" json:"base_url,omitempty"`
	Endpoint     string   `toml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Protocol     string   `toml:"protocol,omitempty" json:"protocol,omitempty"`
	KeyEnv       string   `toml:"key_env,omitempty" json:"key_env,omitempty"`
	KeyEnvPool   string   `toml:"key_env_pool,omitempty" json:"key_env_pool,omitempty"`
	DefaultModel string   `toml:"default_model,omitempty" json:"default_model,omitempty"`
	Model        string   `toml:"model,omitempty" json:"model,omitempty"`
	Models       []string `toml:"models,omitempty" json:"models,omitempty"`
	Auth         string   `toml:"auth,omitempty" json:"auth,omitempty"`
	Note         string   `toml:"note,omitempty" json:"note,omitempty"`
}

func (p Provider) EffectiveModel() string {
	if p.DefaultModel != "" {
		return p.DefaultModel
	}
	if p.Model != "" {
		return p.Model
	}
	if len(p.Models) > 0 {
		return p.Models[0]
	}
	return ""
}

func (p Provider) Display(name string) string {
	if p.Label != "" {
		return p.Label
	}
	return name
}

func (p Provider) EffectiveProtocol() string {
	if p.Protocol == "" {
		return "anthropic"
	}
	return p.Protocol
}

func (p Provider) EffectiveAuth() string {
	switch {
	case p.Auth == "x_api_key":
		return "x-api-key"
	case p.Auth != "":
		return p.Auth
	case p.Protocol == "gemini":
		return "x-goog-api-key"
	default:
		return "bearer"
	}
}

type AgentTemplate string

const (
	TemplateGeneric AgentTemplate = "generic"
	TemplateCodex   AgentTemplate = "codex"
	TemplateClaude  AgentTemplate = "claude"
	TemplateAgy     AgentTemplate = "agy"
	TemplateGemini  AgentTemplate = "gemini" // Legacy Gemini CLI launcher.
)

type Agent struct {
	Default              string           `toml:"default" json:"default"`
	Effort               string           `toml:"effort,omitempty" json:"effort,omitempty"`
	Template             AgentTemplate    `toml:"template,omitempty" json:"template,omitempty"`
	CodexReasoningEffort string           `toml:"codex_reasoning_effort,omitempty" json:"codex_reasoning_effort,omitempty"`
	AgyContextWindow     int              `toml:"agy_context_window,omitempty" json:"agy_context_window,omitempty"`
	Routes               map[string]Route `toml:"routes" json:"routes"`
}

func (a Agent) EffectiveTemplate(name string) AgentTemplate {
	if a.Template != "" {
		return a.Template
	}
	switch name {
	case "default", "claude":
		return TemplateClaude
	case "codex":
		return TemplateCodex
	case "gemini":
		return TemplateGemini
	default:
		return TemplateGeneric
	}
}

func ValidRouteName(name string) bool {
	if len(name) == 0 || len(name) > 64 || strings.HasPrefix(name, "-") {
		return false
	}
	for _, c := range name {
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

type AppConfig struct {
	Listen    string              `toml:"listen" json:"listen"`
	Default   string              `toml:"default" json:"default"`
	Effort    string              `toml:"effort" json:"effort"`
	Retry     Retry               `toml:"retry" json:"retry"`
	Routes    map[string]Route    `toml:"routes" json:"routes"`
	Providers map[string]Provider `toml:"providers" json:"providers"`
	Agents    map[string]Agent    `toml:"agents,omitempty" json:"agents,omitempty"`
}

func EnsureDefaults(p Paths) error {
	if err := p.EnsureHome(); err != nil {
		return fmt.Errorf("create ALKANET_HOME: %w", err)
	}
	_, errToml := os.Stat(p.Config)
	_, errRoutes := os.Stat(p.Routes)
	if os.IsNotExist(errToml) && os.IsNotExist(errRoutes) {
		return WriteAtomic(p.Config, []byte(DefaultTOML), 0o600)
	}
	return nil
}

func ResetDefaultTOML(p Paths) error {
	if err := p.EnsureHome(); err != nil {
		return err
	}
	return WriteAtomic(p.Config, []byte(DefaultTOML), 0o600)
}

func Load(p Paths) (AppConfig, error) {
	if err := EnsureDefaults(p); err != nil {
		return AppConfig{}, err
	}
	if data, err := os.ReadFile(p.Config); err == nil {
		var cfg AppConfig
		if err := toml.Unmarshal(data, &cfg); err != nil {
			return AppConfig{}, fmt.Errorf("invalid TOML configuration in %s: %w", p.Config, err)
		}
		applyDefaults(&cfg)
		return cfg, cfg.validate()
	} else if !os.IsNotExist(err) {
		return AppConfig{}, err
	}

	// 兼容旧版 routes.json + providers.json
	var cfg AppConfig
	rdata, err := os.ReadFile(p.Routes)
	if err != nil {
		return AppConfig{}, fmt.Errorf("read configuration: %w", err)
	}
	if err := json.Unmarshal(rdata, &cfg); err != nil {
		return AppConfig{}, fmt.Errorf("invalid JSON in %s: %w", p.Routes, err)
	}
	pdata, err := os.ReadFile(p.Providers)
	if err != nil {
		return AppConfig{}, fmt.Errorf("read %s: %w", p.Providers, err)
	}
	if err := json.Unmarshal(pdata, &cfg.Providers); err != nil {
		return AppConfig{}, fmt.Errorf("invalid JSON in %s: %w", p.Providers, err)
	}
	applyDefaults(&cfg)
	return cfg, cfg.validate()
}

func SaveTOML(p Paths, cfg AppConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return err
	}
	return WriteAtomic(p.Config, data, 0o600)
}

// Update serializes CLI read-modify-write operations across processes.
func Update(p Paths, change func(*AppConfig) error) error {
	if err := p.EnsureHome(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(p.Home, "config.toml.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockConfig(lock); err != nil {
		return fmt.Errorf("lock configuration: %w", err)
	}
	cfg, err := Load(p)
	if err != nil {
		return err
	}
	if err := change(&cfg); err != nil {
		return err
	}
	return SaveTOML(p, cfg)
}

func (cfg AppConfig) validate() error {
	for name, provider := range cfg.Providers {
		switch provider.EffectiveProtocol() {
		case "anthropic", "openai_chat", "openai_responses", "gemini":
		default:
			return fmt.Errorf("invalid protocol for provider %s: %s", name, provider.Protocol)
		}
	}
	for name, agent := range cfg.Agents {
		if name == "default" || !ValidRouteName(name) {
			return fmt.Errorf("invalid agent name: %q", name)
		}
		switch agent.Template {
		case "", TemplateGeneric, TemplateCodex, TemplateClaude, TemplateAgy, TemplateGemini:
		default:
			return fmt.Errorf("unknown template for agent %s: %q", name, agent.Template)
		}
		switch agent.CodexReasoningEffort {
		case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			return fmt.Errorf("invalid Codex reasoning effort for agent %s: %q", name, agent.CodexReasoningEffort)
		}
		if agent.AgyContextWindow < 0 {
			return fmt.Errorf("agy context window for agent %s must not be negative", name)
		}
		if _, ok := agent.Routes[agent.Default]; !ok {
			return fmt.Errorf("agent %s has no route named %s for its default", name, agent.Default)
		}
		for route := range agent.Routes {
			if !ValidRouteName(route) {
				return fmt.Errorf("invalid route name for agent %s: %q", name, route)
			}
		}
	}
	return nil
}

func applyDefaults(cfg *AppConfig) {
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8788"
	}
	if cfg.Default == "" {
		cfg.Default = "sonnet"
	}
	if cfg.Effort == "" {
		cfg.Effort = "high"
	}
	if cfg.Routes == nil {
		cfg.Routes = map[string]Route{}
	}
	if cfg.Providers == nil {
		cfg.Providers = map[string]Provider{}
	}
	if cfg.Agents == nil {
		cfg.Agents = map[string]Agent{}
	}
	for name, agent := range cfg.Agents {
		if agent.Default == "" {
			agent.Default = "sonnet"
		}
		if agent.Effort == "" && agent.EffectiveTemplate(name) == TemplateClaude {
			agent.Effort = "high"
		}
		cfg.Agents[name] = agent
	}
}

func WriteAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	_ = os.Chmod(tmp, mode)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
