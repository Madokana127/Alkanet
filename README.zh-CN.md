# Alkanet 1.1.325 (`aknt`)

[English](README.md) · 简体中文

Alkanet 是一个通用模型管理器（**A universal model manager**）。Claude Code、Codex、Antigravity CLI（`agy`）、Gemini CLI 及其他可配置 API 地址的客户端可连接 `127.0.0.1:8788`。守护进程 `alkanetd` 根据入站 API 路径和上游供应商配置，执行同协议直通或跨协议转换，并负责加密密钥池、轮询重试与用量统计。

- **CLI (`aknt`)**：Go + Cobra 实现的标准子命令界面。
- **守护进程 (`alkanetd`)**：Rust 实现的异步 HTTP 代理与 AES-256-GCM 加密密钥库。
- **配置 (`config.toml`)**：单文件 TOML 配置，支持热加载。

## 安装

需要 [Rust](https://rustup.rs/)、[Go](https://go.dev/dl/) 和平台常规 C 链接器。工具链版本见 [`Cargo.toml`](Cargo.toml) 和 [`go.mod`](go.mod)。

**Linux / macOS / WSL**

```bash
git clone https://github.com/Madokana127/Alkanet.git
cd Alkanet
./install.sh
```

**Windows（PowerShell）**

```powershell
git clone https://github.com/Madokana127/Alkanet.git
cd Alkanet
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

安装脚本会构建 `alkanetd`（Rust）与 `aknt`（Go）、安装二进制、配置 PATH，并初始化 `~/.config/alkanet/config.toml`（已有配置不会覆盖）。卸载使用 `--uninstall`（或 `-Uninstall`），配置目录保留。

## 快速开始

首次启动没有预设供应商、模型或路由。可在终端运行 `aknt setup`，按 **↑ / ↓** 选择并按 **Enter** 确认。先选一个已有 Agent 或新建档案，再选择档案模板。之后可手动添加供应商，或复用本地配置，每次保存后会返回菜单，直到选择 **Finish setup**。Windows 也可以运行 `.\scripts\setup.ps1`。

| 档案模板 | 专属设置 | 接入方式 |
|---|---|---|
| Generic | 模型别名与默认路由；协议由网关自动识别 | `aknt agent endpoint --agent <name>` |
| Codex | OpenAI Responses；可选推理强度 | `aknt agent run --agent <name>` |
| Claude Code | Anthropic Messages；[Claude Code 专属设置](#接入-claude-code) | `aknt agent on --agent <name>` |
| Antigravity CLI (`agy`) | Gemini API Key 模式；可选上下文窗口，按路由生成自定义模型 | `aknt agent run --agent <name>` |

档案名由你决定，例如 `work-codex` 可以使用 Codex 模板。已有档案可用 `aknt setup` 重新选择模板和设置；路由保留。`agy` 需要支持 `--settings` 的 CLI 版本，Alkanet 通过会话设置和环境变量接入。

引导会显示每条路由的 `alkanet-<alias>` 模型名；新 Agent 的第一条路由是默认路由。可在引导里隐藏输入 API key 并保存到加密密钥库，也可稍后添加。

```bash
aknt setup
aknt router start
aknt agent endpoint --agent my-agent
```

把 `my-agent` 换成引导中选择的档案名。客户端使用 `aknt agent endpoint` 显示的 API 地址、`router.token` 文件内的 token 和 `alkanet-<alias>` 模型名。

## 接入 Claude Code

在引导中选择 **Claude Code** 模板，例如档案名为 `claude`。运行 `aknt agent on --agent claude`，新开的 Claude Code 会话即可接入。要撤销接入，运行 `aknt agent off --agent claude`。同一份 Claude Code 设置一次连接一个档案。

引导可设置 Claude Code 的推理强度，并分别绑定 `fable / opus / sonnet / haiku / subagent` 档位。档位可在 `aknt agent claude` 的看板里查看，未单独配置的档位使用该档案的默认路由。继续使用旧的 Claude Code 全局路由时，先运行 `aknt use --provider <name> [--model <id>]`，再用 `aknt on` 启用或 `aknt off` 关闭。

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

Codex 和 Gemini CLI 各自使用独立档案，可以直接选择已添加的供应商：

```bash
aknt agent use --agent codex --provider local_chat
aknt agent run --agent codex
aknt agent use --agent gemini --provider local_chat
aknt agent run --agent gemini
aknt agent list
```

`agent run` 将 `--` 后的参数传给客户端，例如 `aknt agent run --agent codex -- exec "Say hello"`。连接设置只在该次启动中生效。Gemini CLI 需支持自定义 API Base URL，并使用 API key 或 Gateway 模式。其他客户端可以选择 Generic 模板，用 `aknt agent endpoint --agent my-agent` 查询接入地址。

| 客户端协议 | 本地请求路径（前面可加 `/agents/<id>`） |
|---|---|
| OpenAI Chat Completions | `POST /v1/chat/completions` |
| OpenAI Responses | `POST /v1/responses` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/<model>:generateContent` 或 `:streamGenerateContent?alt=sse` |

上游密钥只需要放进 Alkanet。不同 Agent 的路由放在 `[agents.<id>.routes.<route>]`，复制后互不影响。协议转换的范围见[技术说明](Detail.zh-CN.md#3-多协议转换)。

## 基本概念

- **Agent 路由**：同一个 Agent 可以连接多个供应商。每条路由有自己的模型别名，Agent 可指定其中一条为默认路由。
- **config.toml**：集中管理监听地址、重试策略、Agent 路由和供应商列表，修改保存后自动热加载。
- **密钥池**：同一 provider 可放多把 key（AES-256-GCM 加密存储），失败时自动轮换重试。

## 常用命令

命令采用 `aknt <command> [options]`。直接运行 `aknt` 查看 Agent 和各自的供应商；用 `aknt agent <name>` 查看该客户端的看板。`aknt help` 列出完整命令树和各自选项。

| 目的 | 命令 |
|---|---|
| Agent 与供应商总览 | `aknt` |
| 单个 Agent 的看板 | `aknt agent <name>` |
| 添加密钥（推荐 stdin） | `printf 'sk-xxxx\n' \| aknt key add --provider <name> --stdin` |
| 查看密钥池 | `aknt key list --provider <name>` |
| 查看 / 编辑配置 | `aknt config` / `aknt config edit` |
| 接入、隔离与迁移 Agent | `aknt agent list` / `aknt agent migrate --from <source> --to <target>` |
| 状态与自检 | `aknt status [--check] [--json]` |
| 验证链路 | `aknt test [--target <router\|all\|provider>]` |
| 守护进程控制 / 日志 | `aknt router <start\|stop\|restart>` / `aknt router logs [--lines <count>]` |
| 用量统计 | `aknt stats [--days <count>] [--by <dimension>] [--json]` |
| 补全 / 版本 / 帮助 | `aknt completion --shell <name>` / `aknt --version` / `aknt help` |

## 文档

- [命令参考](Command.zh-CN.md)
- [技术说明](Detail.zh-CN.md)
