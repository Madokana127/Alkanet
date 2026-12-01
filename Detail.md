# Alkanet technical details

English · [简体中文](Detail.zh-CN.md)

## 1. Architecture

Alkanet 1.1.325 ships two binaries: the **Go CLI (`aknt`)** and the **Rust daemon (`alkanetd`)**.

- **`aknt` (Go + Cobra)**: Interactive setup, dashboards and status, TOML configuration, Claude Code settings backup and restoration, daemon management, and usage reports.
- **`alkanetd` (Rust + Tokio/Axum)**: Asynchronous HTTP proxying, SSE usage parsing, key rotation and retry backoff, `stats.json`, and an AES-256-GCM vault with `fs2` cross-process transaction locking. The CLI calls the vault through the internal `alkanetd vault` interface.

```text
Claude Code / Codex / agy / Gemini CLI / other API clients
  │ http://127.0.0.1:8788[/agents/<id>]
  ▼
alkanetd run
  ├─ Verify the local router token
  ├─ Match a model alias, or a Claude Code tier keyword; otherwise use the default route
  ├─ Select a provider and model from the live global or agent route table
  ├─ Decrypt keys.enc and select a key from the provider's pool
  ├─ Detect the client protocol by path and select the upstream protocol from provider.protocol
  ├─ Rewrite the model and credentials, converting protocols when needed
  ├─ Forward a streaming or non-streaming response
  ├─ Rotate keys and retry eligible failures before sending response headers
  └─ Record usage in stats.json
```

The daemon serves `/alkanet/health` (with `/ccms/health` for compatibility), `/v1/models`, and Gemini's `/v1beta/models`. A named profile's model list contains only its own routes. The health response's `agent_activity` tracks the latest protocol and timestamp from authenticated requests within the current daemon process. The global endpoint cannot distinguish clients that share it.

## 2. Configuration (`config.toml`)

Runtime configuration lives in `$ALKANET_HOME/config.toml`, which defaults to `~/.config/alkanet/config.toml`. The legacy `CCMS_HOME` variable is still supported.

A new configuration contains only the local listen and retry settings. Use `aknt setup` or `aknt config edit` to add providers and routes.

- `listen`: Defaults to `127.0.0.1:8788` and must be a loopback address.
- Top-level `default` and `effort`: Default tier (`sonnet`) and reasoning effort (`high`) for legacy global Claude Code routing.
- `[retry]`: `attempts`, `backoff_ms`, `response_timeout_ms`, `connect_timeout_ms`, and `retry_on`.
- `[routes.<tier>]`: Legacy global Claude Code routes. Each of `fable`, `opus`, `sonnet`, `haiku`, and `subagent` can map to a `provider` and `model`.
- `[agents.<id>]`: `default` points to a route under `[agents.<id>.routes.<name>]`. Independent profiles do not fall back to global routes. The name `default` is reserved for the global profile.
- `template`: `generic`, `codex`, `claude`, or `agy`, independent of the profile name. Without an explicit template, legacy profiles named `claude`, `codex`, or `gemini` keep their original integration; other profiles use Generic. Claude Code uses `effort` and tier routes. `codex_reasoning_effort` is optional, as is `agy_context_window` (in tokens) for `agy` custom models.
- `[providers.<name>]`: `label`, `base_url` (which can include a path prefix or API version), `key_env`, `default_model`, `models`, `auth`, and `note`. `protocol` defaults to `anthropic` for compatibility. Authentication can be `bearer`, `x-api-key`, `x-goog-api-key`, `api-key`, or `none`; Gemini defaults to `x-goog-api-key` and other protocols to `bearer`.
- `endpoint`: Overrides the complete upstream URL for generation requests. For example, `https://gateway.example/tenant/chat`, or `https://gateway.example/v1beta/models/{model}:{action}` for Gemini. Token counting and other native operations still use `base_url`.

The daemon reloads configuration when `config.toml`'s modification time or size changes. If `config.toml` is absent, it falls back to the legacy `routes.json` and `providers.json` files when available.

## 3. Protocol conversion

Alkanet recognizes Anthropic Messages, OpenAI Chat Completions, OpenAI Responses, and Gemini `generateContent` by their HTTP paths. Same-protocol forwarding preserves native fields and response bytes. Cross-protocol conversion works between any of the four client and upstream protocols for text, system prompts, representable image inputs, client-side function tools and results, common finish reasons, and usage.

SSE conversion streams text and tool arguments and sends an error event if the stream ends prematurely. Responses custom tools map to functions through a text `input` field. Gemini receives complete tool arguments at once. For cross-protocol follow-up calls, recent Gemini tool signatures are kept in memory per agent, provider, and model, without writing them to disk.

Cross-protocol requests need full conversation history, a single candidate, and HTTP JSON or SSE. Use a same-protocol upstream for provider-hosted tools, WebSocket transport, Responses `previous_response_id`, `conversation` or `background`, Gemini `cachedContent`, private reasoning state, and other features with no equivalent. The router calls supported upstream token-count endpoints when available and otherwise estimates by request size. Clients can send the local token in `Authorization: Bearer`, `x-api-key`, or `x-goog-api-key`; native Gemini paths also accept `?key=`.

## 4. Integrations and settings restoration

The first `aknt on` from a non-router state saves the previous managed environment variables and top-level `model` to `$ALKANET_HOME/settings.previous.json` with mode `0600`. Before changing the settings, Alkanet also writes `<settings>.alkanet.bak`. `aknt off` removes the managed values, restores that snapshot, and deletes the snapshot file while keeping unrelated settings added during routing.

`aknt agent on --agent <name>` uses the same backup workflow for a named Claude Code profile. For Codex, `agy`, and Gemini CLI, `agent run` passes settings through session arguments or child-process environment variables. `agy` uses `--settings` with a temporary configuration file. Generic profiles use the URLs shown by `aknt agent endpoint --agent <name>`. Profile migration copies routing configuration; profiles can share a provider's encrypted key pool or use different providers and pools.

## 5. Key vault and security boundaries

- `keys.enc` uses AES-256-GCM and remains compatible with vault formats 0.1 and 0.2 and the `ccms-keystore:<version>:<mode>` AAD. Supported modes are `keyfile` (`keystore.key`) and `passphrase` (`ALKANET_KEYSTORE_PASSPHRASE` or `CCMS_KEYSTORE_PASSPHRASE`, using scrypt with N=16384, r=8, p=1).
- Writes and `rekey` hold an exclusive `keystore.lock` and use a journal for recovery.
- Each configuration directory gets its own random 32-byte base64url `router.token` with mode `0600`.
- The daemon does not inherit system `http_proxy` settings. Set `ALKANET_PROXY` (or legacy `CCMS_PROXY`) to use an upstream proxy.
- An older CLI could have stored an unset `key_env_pool` as an empty string. If a key ended up in an unnamed pool, Alkanet cannot determine its provider. Re-add the key to the intended pool with `aknt key add --provider <name> --stdin`.

## 6. Platform verification

- **Windows**: Run `cargo fmt --check`, `cargo clippy --all-targets`, `cargo test --all-targets`, `go vet ./...`, and `go test ./...`.
- **Linux / WSL**: The same checks apply. After building, `./scripts/validate.sh` (retained in the development workspace) can verify an isolated runtime.
- **macOS**: Uses the Unix implementation; testing on a physical Mac has not yet been done.
