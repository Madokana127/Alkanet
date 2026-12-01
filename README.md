# Alkanet 1.1.0 (`aknt`)

Alkanet 是一个通用模型管理器（**A universal model manager**）。Claude Code、Codex、Gemini CLI 及其他可配置 API 地址的客户端可连接 `127.0.0.1:8788`。守护进程 `alkanetd` 根据入站 API 路径和上游供应商配置，执行同协议直通或跨协议转换，并负责加密密钥池、轮询重试与用量统计。

- **CLI (`aknt`)**：Go + Cobra 实现的标准子命令界面。
- **守护进程 (`alkanetd`)**：Rust 实现的异步 HTTP 代理与 AES-256-GCM 加密密钥库。
- **配置 (`config.toml`)**：单文件 TOML 配置，支持热加载。

## 安装

需要 Rust 1.82+（<https://rustup.rs>）、Go 1.22+（<https://go.dev/dl/>）和平台常规 C 链接器。

**Linux / macOS / WSL**

```bash
git clone https://github.com/Madokana127/ccms.git
cd ccms
./install.sh
```

**Windows（PowerShell）**

```powershell
git clone https://github.com/Madokana127/ccms.git
cd ccms
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

安装脚本会构建 `alkanetd`（Rust）与 `aknt`（Go）、安装二进制、配置 PATH，并初始化 `~/.config/alkanet/config.toml`（已有配置不会覆盖）。卸载使用 `--uninstall`（或 `-Uninstall`），配置目录保留。

## 快速开始

```bash
printf 'sk-xxxx\n' | aknt key add --provider deepseek --stdin
aknt use --provider deepseek --model deepseek-v4-pro
aknt on
aknt test --target router
claude
```

`aknt on` 会启动 `alkanetd` 并写入 Claude Code 的 `settings.json`；新开一个 `claude` 会话生效。关闭路由执行 `aknt off`。

## 接入其他 Agent

在 `aknt config edit` 中添加上游供应商。例如，为本机的 OpenAI 兼容服务配置 Chat Completions：

```toml
[providers.local_chat]
protocol = "openai_chat"
base_url = "http://127.0.0.1:8000/v1"
auth = "none"
default_model = "my-model"
```

上游协议可选 `anthropic`、`openai_chat`、`openai_responses`、`gemini`。需要密钥的供应商应配置 `key_env`，然后用 `aknt key add --provider <name> --stdin` 导入。也可以通过 `endpoint` 指定完整的生成 URL。

```bash
aknt agent on --agent claude
aknt agent migrate --from claude --to codex
aknt agent use --agent codex --provider local_chat
aknt agent run --agent codex
aknt agent migrate --from claude --to gemini
aknt agent run --agent gemini
aknt agent list
```

`agent run` 将 `--` 后的参数传给客户端，例如 `aknt agent run --agent codex -- exec "Say hello"`。连接设置只在该次启动中生效。Gemini CLI 需支持自定义 API Base URL，并使用 API key 或 Gateway 模式。其他客户端可以自行接入：

```bash
aknt agent migrate --from default --to my-agent
aknt router start
aknt agent endpoint --agent my-agent
```

| 客户端协议 | 本地请求路径（前面可加 `/agents/<id>`） |
|---|---|
| OpenAI Chat Completions | `POST /v1/chat/completions` |
| OpenAI Responses | `POST /v1/responses` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/<model>:generateContent` 或 `:streamGenerateContent?alt=sse` |

客户端使用 `agent endpoint` 显示的 `router.token` 和 `alkanet-<route>` 模型名；上游密钥只需要放进 Alkanet。不同 Agent 的路由放在 `[agents.<id>.routes.<route>]`，复制后互不影响。协议转换的范围见 [Detail.md](Detail.md#3-多协议转换)。

## 基本概念

- **档位**：`fable / opus / sonnet / haiku / subagent` 五档独立路由。
- **config.toml**：集中管理监听地址、默认档位、重试策略、五档路由与供应商列表，修改保存后自动热加载。
- **密钥池**：同一 provider 可放多把 key（AES-256-GCM 加密存储），失败时自动轮换重试。

## 常用命令

命令采用 `aknt <command> [options]`。直接运行 `aknt` 打开看板；`aknt help` 列出完整命令树和各自选项，也可用 `aknt <command> --help` 查看单条命令。

| 目的 | 命令 |
|---|---|
| 看板（模式 / 档位 / 路由 / 密钥） | `aknt` |
| 添加密钥（推荐 stdin） | `printf 'sk-xxxx\n' \| aknt key add --provider <name> --stdin` |
| 查看密钥池 | `aknt key list --provider <name>` |
| 五档统一切换 | `aknt use --provider <name> [--model <id>]` |
| 查看 / 编辑配置 | `aknt config` / `aknt config edit` |
| 启用 / 关闭旧全局 Claude 路由 | `aknt on` / `aknt off` |
| 接入、隔离与迁移 Agent | `aknt agent list` / `aknt agent migrate --from <source> --to <target>` |
| 状态与自检 | `aknt status [--check] [--json]` |
| 验证链路 | `aknt test [--target <router\|all\|provider>]` |
| 守护进程控制 / 日志 | `aknt router <start\|stop\|restart>` / `aknt router logs [--lines <count>]` |
| 用量统计 | `aknt stats [--days <count>] [--by <dimension>] [--json]` |
| 补全 / 版本 / 帮助 | `aknt completion --shell <name>` / `aknt --version` / `aknt help` |

## 文档

- [Commend.md](Commend.md)：完整命令参考。
- [Detail.md](Detail.md)：架构、配置、密钥库、安全边界与可靠性说明。
