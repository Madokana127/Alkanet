# Alkanet command reference (`aknt`)

English · [简体中文](Command.zh-CN.md)

Use `aknt <command> [options]`. Run `aknt` to see connected agents and their providers, `aknt help` to see the full command tree, or `aknt <command> --help` to see that command's options.

## Status and configuration

| Command | Description |
|---|---|
| `aknt on` / `aknt off` | Connect Claude Code to the global route or restore its previous settings |
| `aknt status [--check] [--json]` | Show router and vault status; add environment checks and/or select JSON output |
| `aknt use --provider <name> [--model <id>]` | Set the five global Claude Code routes to one provider and model |
| `aknt config` | Show the active routes and providers |
| `aknt config path` | Print the configuration path, creating an initial file without providers or routes if needed |
| `aknt config edit` | Open `config.toml` in `$EDITOR` and validate it after saving |
| `aknt config reset --force` | Replace `config.toml` with the built-in configuration |

## Agent integrations

| Command | Description |
|---|---|
| `aknt setup` | Open the interactive setup wizard. Pick an agent name and a Generic, Codex, Claude Code, or Antigravity CLI (`agy`) template, then link providers |
| `aknt agent <name>` | Open one agent's dashboard. Only the Claude Code dashboard shows tiers. If the name matches a subcommand, use `aknt agent -- <name>` |
| `aknt agent list [--json]` | Show available clients, independent configurations, and recent activity |
| `aknt agent use --agent <name> --provider <name> [--model <id>]` | Create or switch an agent's independent routes |
| `aknt agent migrate --from <source> --to <target>` | Copy routes, the default route selection, and effort to a new agent. Use `default` as the source for global routes |
| `aknt agent endpoint --agent <name>` | Show base URLs, the default model, and the local token file |
| `aknt agent on --agent <name>` | Connect the named Claude Code profile. For the legacy name `claude`, a missing profile can be copied from configured global routes |
| `aknt agent off --agent <name>` | Restore Claude Code's previous settings when this profile is linked |
| `aknt agent run --agent <name> [-- <client-args>...]` | Launch the client selected by a Codex, `agy`, or legacy Gemini CLI profile. Everything after `--` goes to the client |

## Keys and vault

| Command | Description |
|---|---|
| `aknt key add --provider <name> --stdin` | Import one or more keys from standard input |
| `aknt key add --provider <name> --key <value>` | Add one key from the command line |
| `aknt key list --provider <name>` | List masked keys; `ls` is an alias |
| `aknt key remove --provider <name> --index <n>` | Remove the key at the 1-based list index; `rm` is an alias |
| `aknt key clear --provider <name>` | Remove all keys for a provider |
| `aknt key seal` | Import plaintext `keys.env` entries into the encrypted vault |
| `aknt key rekey` | Rotate the master key or change the vault mode |

## Router, models, and usage

| Command | Description |
|---|---|
| `aknt router start` / `stop` / `restart` | Manage the `alkanetd` process |
| `aknt router logs [--lines <count>]` | Show recent log entries (default: 40 lines) |
| `aknt models --provider <name>` | List the provider's available models |
| `aknt test [--target <router\|all\|provider>]` | Send a test request (default: `router`) |
| `aknt stats [--days <count>] [--by <model\|provider\|tier>] [--json]` | Show usage (default: 7 days). `--by` selects a text breakdown; JSON includes the full report |
| `aknt stats reset [--force]` | Clear statistics. `--force` skips confirmation |
| `aknt completion --shell <bash\|zsh\|fish\|powershell>` | Generate a shell completion script |
| `aknt --version` / `aknt version` | Show the installed version |
