# Alkanet 1.1.67 (`aknt`)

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

首次启动没有预设供应商、模型或路由。可在终端运行 `aknt setup`，按 **↑ / ↓** 选择并按 **Enter** 确认。先选一个已有 Agent 名称或新建档案，再输入供应商名称、协议、URL 和模型 ID，或从本地配置中复用供应商。每次保存后会返回菜单，可继续添加，也可选择 **Finish setup**。Windows 还可以运行 `.\scripts\setup.ps1`。

引导会显示每条路由的 `alkanet-<alias>` 模型名；新 Agent 的第一条路由是默认路由。可在引导里隐藏输入 API key 并保存到加密密钥库，也可稍后添加。

```bash
aknt setup
aknt router start
aknt agent endpoint --agent <name>
```

如果在引导中配置了名为 `claude` 的 Agent，可用 `aknt agent on --agent claude` 接入 Claude Code；新开的会话会生效。要使用全局五档路由，先通过 `aknt use --provider <name>` 指定一个已配置的供应商，再执行 `aknt on`。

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

以已经配置好的 `claude` 为例，可以复制它的路由给其他客户端，再单独调整：

```bash
aknt agent migrate --from claude --to codex
aknt agent use --agent codex --provider local_chat
aknt agent run --agent codex
aknt agent migrate --from claude --to gemini
aknt agent run --agent gemini
aknt agent list
```

`agent run` 将 `--` 后的参数传给客户端，例如 `aknt agent run --agent codex -- exec "Say hello"`。连接设置只在该次启动中生效。Gemini CLI 需支持自定义 API Base URL，并使用 API key 或 Gateway 模式。其他客户端可以自行接入：

```bash
aknt setup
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

命令采用 `aknt <command> [options]`。直接运行 `aknt` 查看 Agent 和各自的供应商。Claude Code 在设置指向 Alkanet 时显示；其他 Agent 在配置独立路由后显示。运行 `aknt agent <name>` 查看单独看板：Claude Code 显示档位和设置路径，Codex 和 Gemini CLI 显示协议、入口及默认模型。`aknt help` 列出完整命令树和各自选项。

| 目的 | 命令 |
|---|---|
| Agent 与供应商总览 | `aknt` |
| 单个 Agent 的看板 | `aknt agent <name>` |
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
