# Alkanet 1.1.325 (`aknt`)

English · [简体中文](README.zh-CN.md)

Alkanet is a **universal model manager**. Claude Code, Codex, Antigravity CLI (`agy`), Gemini CLI, and other clients with configurable API endpoints can connect to `127.0.0.1:8788`. The `alkanetd` daemon matches the request path to the client protocol, forwards or converts requests for the selected provider, and manages encrypted API key pools, retries, and usage statistics.

- **CLI (`aknt`)**: Go and Cobra.
- **Daemon (`alkanetd`)**: An asynchronous HTTP proxy and AES-256-GCM key vault written in Rust.
- **Configuration (`config.toml`)**: One TOML file that reloads automatically.

## Install

You need [Rust](https://rustup.rs/), [Go](https://go.dev/dl/), and your platform's C linker. See [`Cargo.toml`](Cargo.toml) and [`go.mod`](go.mod) for toolchain versions.

**Linux / macOS / WSL**

```bash
git clone https://github.com/Madokana127/Alkanet.git
cd Alkanet
./install.sh
```

**Windows (PowerShell)**

```powershell
git clone https://github.com/Madokana127/Alkanet.git
cd Alkanet
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

The installers build and install `alkanetd` and `aknt`, configure `PATH`, and create `~/.config/alkanet/config.toml` if it does not exist. Use `--uninstall` on Linux/macOS/WSL or `-Uninstall` on Windows to remove the binaries while keeping your configuration.

## Quick start

Alkanet starts with no preset providers, models, or routes. Run `aknt setup` in a terminal and use **↑ / ↓** to move and **Enter** to confirm. Select an existing agent profile or create one, then choose a template. Add providers manually or reuse locally configured providers. After saving each link, the wizard returns to the menu. Choose **Finish setup** when done. On Windows, `.\scripts\setup.ps1` also launches the wizard.

| Profile template | Client-specific settings | Connect |
|---|---|---|
| Generic | Model aliases and a default route; the gateway detects the protocol | `aknt agent endpoint --agent <name>` |
| Codex | OpenAI Responses and optional reasoning effort | `aknt agent run --agent <name>` |
| Claude Code | Anthropic Messages and [Claude Code settings](#connect-claude-code) | `aknt agent on --agent <name>` |
| Antigravity CLI (`agy`) | Gemini API key mode, custom models generated from routes, and an optional context window | `aknt agent run --agent <name>` |

Profile names are independent of templates. For example, `work-codex` can use the Codex template. Rerun `aknt setup` to change a profile's template or settings while keeping its routes. The `agy` launcher requires a CLI version that supports `--settings` and supplies the connection settings for that session.

The wizard shows an `alkanet-<alias>` model for each route. The first route is the default for a new profile. API keys entered in the wizard are hidden and saved to the encrypted vault. You can also add them later.

```bash
aknt setup
aknt router start
aknt agent endpoint --agent my-agent
```

Replace `my-agent` with the profile name you chose. Use the API URL, the contents of the `router.token` file, and the `alkanet-<alias>` model shown by `aknt agent endpoint`.

## Connect Claude Code

Choose the **Claude Code** template in setup. For a profile named `claude`, run `aknt agent on --agent claude` and start a new Claude Code session. Use `aknt agent off --agent claude` to restore the previous settings. One Claude Code settings file can be linked to one profile at a time.

The wizard lets you set Claude Code's effort and assign routes to the `fable`, `opus`, `sonnet`, `haiku`, and `subagent` tiers. Run `aknt agent claude` to see these assignments. Unassigned tiers use the profile's default route. For legacy Claude Code global routes, use `aknt use --provider <name> [--model <id>]`, followed by `aknt on` to connect or `aknt off` to disconnect.

## Connect other agents

You can add an upstream provider in `aknt config edit`. For example, to use a local server that accepts OpenAI Chat Completions:

```toml
[providers.local_chat]
protocol = "openai_chat"
base_url = "http://127.0.0.1:8000/v1"
auth = "none"
default_model = "my-model"
```

Supported upstream protocols are `anthropic`, `openai_chat`, `openai_responses`, and `gemini`. For a provider that requires a key, configure `key_env` and import a key with `aknt key add --provider <name> --stdin`. Use `endpoint` to override the complete generation URL.

Codex and Gemini CLI can each use a separate profile with a provider you already configured:

```bash
aknt agent use --agent codex --provider local_chat
aknt agent run --agent codex
aknt agent use --agent gemini --provider local_chat
aknt agent run --agent gemini
aknt agent list
```

`agent run` passes arguments after `--` to the client, for example `aknt agent run --agent codex -- exec "Say hello"`. The connection settings apply to that launch only. Gemini CLI requires support for a custom API base URL and API key or gateway mode. For other clients, use the Generic template and get the endpoint from `aknt agent endpoint --agent my-agent`.

| Client protocol | Local request path (optionally prefixed with `/agents/<id>`) |
|---|---|
| OpenAI Chat Completions | `POST /v1/chat/completions` |
| OpenAI Responses | `POST /v1/responses` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/<model>:generateContent` or `:streamGenerateContent?alt=sse` |

Upstream keys stay in Alkanet. Each profile has its own routes under `[agents.<id>.routes.<route>]`; you can copy and edit a profile's routes independently. See [protocol conversion](Detail.md#3-protocol-conversion) for details.

## Key concepts

- **Agent routes**: One agent can link to multiple providers. Each route has a model alias, and one route is the default.
- **`config.toml`**: Holds the listen address, retry settings, routes, and providers. Changes reload automatically.
- **Key pools**: A provider can have multiple AES-256-GCM-encrypted keys. The router rotates keys and retries when an attempt fails.

## Common commands

Use `aknt <command> [options]`. Run `aknt` for the agent and provider overview, `aknt agent <name>` for one dashboard, and `aknt help` for all commands and options.

| Task | Command |
|---|---|
| Agent and provider overview | `aknt` |
| Agent dashboard | `aknt agent <name>` |
| Import a key from standard input | `printf 'sk-xxxx\n' \| aknt key add --provider <name> --stdin` |
| List masked keys | `aknt key list --provider <name>` |
| View or edit configuration | `aknt config` / `aknt config edit` |
| List or copy profiles | `aknt agent list` / `aknt agent migrate --from <source> --to <target>` |
| Status and environment checks | `aknt status [--check] [--json]` |
| Test a connection | `aknt test [--target <router\|all\|provider>]` |
| Manage the daemon or read logs | `aknt router <start\|stop\|restart>` / `aknt router logs [--lines <count>]` |
| Usage statistics | `aknt stats [--days <count>] [--by <dimension>] [--json]` |
| Completion, version, and help | `aknt completion --shell <name>` / `aknt --version` / `aknt help` |

## Documentation

- [Command reference](Command.md)
- [Technical details](Detail.md)
