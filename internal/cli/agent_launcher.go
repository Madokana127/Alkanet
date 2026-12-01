package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Madokana127/alkanet/internal/config"
	"github.com/Madokana127/alkanet/internal/settings"
)

func templateExecutable(template config.AgentTemplate) string {
	switch template {
	case config.TemplateClaude, config.TemplateCodex, config.TemplateAgy, config.TemplateGemini:
		return string(template)
	default:
		return ""
	}
}

func printAgentEndpoints(out io.Writer, p config.Paths, listen, name string, profile config.Agent) {
	base := agentBase(listen, name)
	template := profile.EffectiveTemplate(name)
	if name == "default" {
		template = config.TemplateGeneric
	}
	fmt.Fprintf(out, "Template                  %s\n", templateLabel(template))
	switch template {
	case config.TemplateCodex:
		fmt.Fprintf(out, "OpenAI Base URL           %s/v1\nOpenAI Responses          %s/v1/responses\n", base, base)
	case config.TemplateClaude:
		fmt.Fprintf(out, "Anthropic Base URL        %s\nAnthropic Messages        %s/v1/messages\n", base, base)
	case config.TemplateAgy, config.TemplateGemini:
		fmt.Fprintf(out, "Gemini Base URL           %s\nGemini generateContent    %s/v1beta/models/alkanet-%s:generateContent\n", base, base, profile.Default)
	default:
		fmt.Fprintf(out, "Anthropic Base URL        %s\n", base)
		fmt.Fprintf(out, "OpenAI Base URL           %s/v1\nOpenAI Chat Completions   %s/v1/chat/completions\nOpenAI Responses          %s/v1/responses\n", base, base, base)
		fmt.Fprintf(out, "Gemini Base URL           %s\nGemini generateContent    %s/v1beta/models/alkanet-%s:generateContent\n", base, base, profile.Default)
	}
	fmt.Fprintf(out, "Default Model             alkanet-%s\nLocal Token File          %s\n", profile.Default, p.RouterToken)
}

func runAgent(p config.Paths, cfg config.AppConfig, name string, args []string) error {
	profile, ok := agentProfile(cfg, name)
	if !ok {
		return fmt.Errorf("%s is not configured; run aknt setup to create a profile", name)
	}
	template := profile.EffectiveTemplate(name)
	switch template {
	case config.TemplateClaude:
		return fmt.Errorf("use aknt agent on --agent %s to connect Claude Code", name)
	case config.TemplateGeneric:
		return fmt.Errorf("use aknt agent endpoint --agent %s to configure a generic client", name)
	case config.TemplateAgy:
		for _, arg := range args {
			if arg == "--settings" || strings.HasPrefix(arg, "--settings=") {
				return errors.New("the agy template provides its own session --settings")
			}
		}
	}
	bin, err := exec.LookPath(templateExecutable(template))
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
	noProxy := strings.Trim(os.Getenv("NO_PROXY")+",localhost,127.0.0.1,::1", ",")
	env := append(os.Environ(), "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	switch template {
	case config.TemplateCodex:
		overrides := []string{
			"-c", `model_provider="alkanet"`,
			"-c", "model=" + strconv.Quote(model),
			"-c", `model_providers.alkanet.name="Alkanet"`,
			"-c", "model_providers.alkanet.base_url=" + strconv.Quote(base+"/v1"),
			"-c", `model_providers.alkanet.wire_api="responses"`,
			"-c", `model_providers.alkanet.env_key="ALKANET_ROUTER_TOKEN"`,
			"-c", `model_providers.alkanet.supports_websockets=false`,
			"-c", `web_search="disabled"`,
		}
		if profile.CodexReasoningEffort != "" {
			overrides = append(overrides, "-c", "model_reasoning_effort="+strconv.Quote(profile.CodexReasoningEffort))
		}
		args = append(overrides, args...)
		env = append(env, "ALKANET_ROUTER_TOKEN="+token)
	case config.TemplateAgy:
		sessionFile, err := writeAgySession(profile)
		if err != nil {
			return err
		}
		defer os.Remove(sessionFile)
		args = append([]string{"--settings", sessionFile, "--model", model}, args...)
		env = agyEnvironment(env, base, token)
	case config.TemplateGemini:
		env = append(env,
			"GOOGLE_GEMINI_BASE_URL="+base, "GEMINI_API_KEY="+token, "GOOGLE_API_KEY="+token,
			"GOOGLE_GENAI_USE_GCA=false", "GOOGLE_GENAI_USE_VERTEXAI=false", "GEMINI_MODEL="+model,
		)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func writeAgySession(profile config.Agent) (string, error) {
	type agyModel struct {
		ModelName     string `json:"modelName"`
		Label         string `json:"label"`
		MaxTokens     int    `json:"maxTokens,omitempty"`
		ToolFormatter string `json:"toolFormatterType"`
	}
	models := make(map[string]agyModel, len(profile.Routes))
	for alias := range profile.Routes {
		model := "alkanet-" + alias
		models[model] = agyModel{
			// agy uses the short model name with GOOGLE_GEMINI_BASE_URL.
			ModelName: "gemini-api://" + model, Label: model, MaxTokens: profile.AgyContextWindow,
			ToolFormatter: "TOOL_FORMATTER_TYPE_NONE",
		}
	}
	session := map[string]any{
		"modelProvider":      "gemini",
		"customModelsConfig": map[string]any{"customModels": models},
	}
	file, err := os.CreateTemp("", "alkanet-agy-*.json")
	if err != nil {
		return "", err
	}
	writeErr := json.NewEncoder(file).Encode(session)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write agy session settings: %w", err)
	}
	return file.Name(), nil
}

func agyEnvironment(env []string, base, token string) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		switch name {
		case "AGY_ACCOUNT", "AGY_ADC_AUTH", "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL":
			continue
		}
		if !strings.HasPrefix(name, "AGY_LLM_GATEWAY_") {
			out = append(out, entry)
		}
	}
	return append(out, "GEMINI_API_KEY="+token, "GOOGLE_GEMINI_BASE_URL="+base)
}
