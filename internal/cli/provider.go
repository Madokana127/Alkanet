package cli

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Madokana127/alkanet/internal/config"
)

func providerURL(provider config.Provider, path string) (string, error) {
	base, err := url.Parse(provider.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.Fragment != "" ||
		(base.Scheme != "http" && base.Scheme != "https") {
		return "", fmt.Errorf("invalid provider base_url")
	}
	prefix := strings.TrimRight(base.EscapedPath(), "/")
	for _, version := range []string{"/v1", "/v1beta", "/v1alpha"} {
		if !strings.HasSuffix(prefix, version) {
			continue
		}
		for _, pathVersion := range []string{"/v1/", "/v1beta/", "/v1alpha/"} {
			if strings.HasPrefix(path, pathVersion) {
				path = "/" + strings.TrimPrefix(path, pathVersion)
				break
			}
		}
		break
	}
	base.RawPath = prefix + path
	base.Path, err = url.PathUnescape(base.RawPath)
	if err != nil {
		return "", err
	}
	return base.String(), nil
}

func providerSample(provider config.Provider, model string) (string, any, error) {
	var path string
	var payload any
	modelSegment := url.PathEscape(strings.TrimPrefix(model, "models/"))
	switch provider.EffectiveProtocol() {
	case "openai_chat":
		path = "/v1/chat/completions"
		payload = map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "say ok"}}}
	case "openai_responses":
		path = "/v1/responses"
		payload = map[string]any{"model": model, "input": "say ok", "store": false}
	case "gemini":
		path = "/v1beta/models/" + modelSegment + ":generateContent"
		payload = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]string{"text": "say ok"}}}}}
	default:
		path = "/v1/messages"
		payload = map[string]any{
			"model": model, "max_tokens": 16,
			"messages": []map[string]string{{"role": "user", "content": "say ok"}},
		}
	}
	if provider.Endpoint != "" {
		endpoint := strings.NewReplacer("{model}", modelSegment, "{action}", "generateContent").Replace(provider.Endpoint)
		return endpoint, payload, nil
	}
	target, err := providerURL(provider, path)
	return target, payload, err
}

func providerDiagnosticKey(p config.Paths, name string, provider config.Provider) (string, error) {
	if provider.EffectiveAuth() == "none" {
		return "", nil
	}
	keys, err := fetchProviderKeys(p, name)
	if err != nil {
		return "", err
	}
	if len(keys) == 0 {
		return "", fmt.Errorf("%s has no API keys", name)
	}
	return keys[0], nil
}

func setProviderHeaders(req *http.Request, provider config.Provider, key string) {
	if provider.EffectiveProtocol() == "anthropic" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	switch auth := provider.EffectiveAuth(); auth {
	case "x-api-key", "x-goog-api-key", "api-key":
		req.Header.Set(auth, key)
	case "none":
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}
