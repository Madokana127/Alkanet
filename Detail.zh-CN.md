# Alkanet 技术说明

[English](Detail.md) · 简体中文

## 1. 架构与分工

Alkanet 1.1.325 采用 **Go CLI (`aknt`) + Rust 守护进程 (`alkanetd`)** 双二进制架构：

- **`aknt`（Go + Cobra）**：负责命令行交互、看板与状态展示、TOML 配置管理（`config.toml`）、Claude `settings.json` 接管与恢复、守护进程启停控制与统计聚合展示。
- **`alkanetd`（Rust + Tokio/Axum）**：负责高性能 HTTP 代理、SSE 流式 usage 解析、多 key 轮询与退避重试、`stats.json` 写入，以及 AES-256-GCM 加密密钥库与 `fs2` 跨进程事务锁（通过内部 `alkanetd vault ...` 命令供 `aknt` 调用）。

```
Claude Code / Codex / agy / Gemini CLI / 其他 API 客户端
  │ http://127.0.0.1:8788[/agents/<id>]
  ▼
alkanetd run
  ├─ 校验本机 router token
  ├─ 匹配模型别名；Claude Code 支持档位关键字；未匹配时使用默认路由
  ├─ 全局或 Agent 独立路由 → provider + model（mtime 热加载）
  ├─ 解密 keys.enc，按 provider 游标取一把 key
  ├─ 按路径识别客户端协议，按 provider.protocol 选择上游协议
  ├─ 改写 JSON 或 Gemini 路径中的模型；替换鉴权；必要时转换协议
  ├─ 上游转发（流式 / 非流式）
  ├─ 响应头前失败 → 换 key / 退避重试
  └─ 解析 usage → stats.json
```

守护进程提供 `/alkanet/health`（兼容 `/ccms/health`）、`/v1/models` 和 Gemini 的 `/v1beta/models`。命名 Agent 的模型列表只显示该 Agent 的路由。健康响应的 `agent_activity` 在当前守护进程内按已鉴权请求记录最后使用的协议和时间；全局入口无法区分共用该地址的客户端。

## 2. 配置（`config.toml`）

运行期配置默认位于 `$ALKANET_HOME/config.toml`（默认 `~/.config/alkanet/config.toml`；环境变量仍兼容 `CCMS_HOME`）。

新建的配置只包含本地监听和重试参数。使用 `aknt setup` 或 `aknt config edit` 添加供应商和路由。

- `listen`：默认 `127.0.0.1:8788`，仅允许回环地址。
- 顶层 `default` / `effort`：旧全局 Claude Code 配置的默认档位（`sonnet`）与推理强度（`high`）。
- `[retry]`：`attempts`、`backoff_ms`、`response_timeout_ms`、`connect_timeout_ms`、`retry_on`。
- `[routes.<tier>]`：旧全局 Claude Code 路由；`fable / opus / sonnet / haiku / subagent` 可分别绑定 `provider` 与 `model`。
- `[agents.<id>]`：`default` 指向 `[agents.<id>.routes.<name>]` 中的一条路由。独立档案不回退到全局路由；`default` 为保留的全局档案名。
- `template` 可设为 `generic`、`codex`、`claude` 或 `agy`，与档案名独立。未声明模板的旧 `claude`、`codex`、`gemini` 档案沿用原来的接入方式；其他旧档案视为通用档案。Claude Code 使用 `effort` 和专属档位；`codex_reasoning_effort` 是可选的 Codex 推理强度；`agy_context_window` 是可选的 `agy` 自定义模型上下文窗口（tokens）。
- `[providers.<name>]`：`label`、`base_url`（可包含路径前缀或 API 版本）、`key_env`、`default_model`、`models`、`auth`、`note`。`protocol` 缺省为 `anthropic`，兼容旧配置。`auth` 可选 `bearer`、`x-api-key`、`x-goog-api-key`、`api-key`、`none`；Gemini 缺省用 `x-goog-api-key`，其它协议缺省用 `bearer`。
- `endpoint` 可覆盖生成请求的完整上游 URL，例如 `https://gateway.example/tenant/chat`，Gemini 可用 `https://gateway.example/v1beta/models/{model}:{action}`。计数和其它原生操作仍用 `base_url`。

`alkanetd` 按 `config.toml` 的 `(mtime, len)` 自动热加载；若 `config.toml` 不存在且存在旧版 `routes.json` + `providers.json`，则自动回退读取旧版 JSON 配置。

## 3. 多协议转换

按 HTTP 路径识别 Anthropic Messages、OpenAI Chat Completions、OpenAI Responses 与 Gemini `generateContent`。同协议保留原生字段和响应字节；跨协议支持四种入口与四种上游的任意组合，包括文本、系统提示、可映射的图像输入、客户端函数工具与工具结果、主要结束原因和用量。SSE 增量转发文本和工具参数；遇到断流会发错误事件。Responses 的客户端自定义工具通过文本 `input` 字段映射到函数工具；Gemini 的完整工具参数一次性发送，且跨协议回传时按 Agent、供应商和模型在内存中保留近期工具签名，不落盘。

跨协议接入使用完整会话历史、单候选、HTTP JSON 或 SSE。供应商托管工具、WebSocket、Responses 的 `previous_response_id` / `conversation` / `background`、Gemini 的 `cachedContent`、私有推理状态及其它没有对应格式的专属能力，应使用同协议上游。跨协议计数优先调用支持计数的上游；没有计数端点时按请求体字节数估算。调用者可用 `Authorization: Bearer`、`x-api-key` 或 `x-goog-api-key` 携带本地 token，Gemini 原生路径也接受 `?key=`。

## 4. 模式切换与 settings 回滚

`aknt on` 首次从非路由状态启用时，将受管环境变量与顶层 `model` 的原值快照到 `$ALKANET_HOME/settings.previous.json`（权限 600），每次改写前备份为 `<settings>.alkanet.bak`（权限 600）。`aknt off` 移除受管值、恢复前状态并删除 `settings.previous.json`，保留路由期间新增的未受管配置。

`aknt agent on --agent <name>` 为所选的 Claude Code 档案使用相同的快照和备份流程。Codex、`agy` 和 Gemini CLI 的 `agent run` 使用会话参数或子进程环境；`agy` 通过 `--settings` 使用临时配置文件。自定义 Agent 用 `aknt agent endpoint --agent <name>` 查询接入地址。迁移复制 Alkanet 的路由配置，多个 Agent 可以引用同一加密供应商密钥池，也可以使用不同的供应商和密钥池。

## 5. 密钥库与安全边界

- `keys.enc` 采用 AES-256-GCM 加密，保留对 0.1/0.2 密钥库格式与 `ccms-keystore:<version>:<mode>` AAD 的完全兼容；支持 `keyfile`（`keystore.key`）与 `passphrase`（`ALKANET_KEYSTORE_PASSPHRASE` / `CCMS_KEYSTORE_PASSPHRASE`，scrypt N=16384, r=8, p=1）两种模式。
- 所有写事务与 `rekey` 均持有 `keystore.lock` 排他锁并带 journal 恢复机制。
- `router.token` 为每个配置目录随机生成的 32 字节 base64url token（权限 600）。
- 默认不继承系统 `http_proxy`；需要上游代理时显式设置 `ALKANET_PROXY`（兼容 `CCMS_PROXY`）。
- 旧版 CLI 可能曾将缺省的 `key_env_pool` 写成空字符串。如果旧密钥实际保存在空名称的池中，无法确定它属于哪个供应商；请用 `aknt key add --provider <name> --stdin` 将其加入明确的供应商池。

## 6. 平台验证范围

- Windows 原生：可运行 `cargo fmt --check`、`cargo clippy --all-targets`、`cargo test --all-targets`、`go vet ./...` 和 `go test ./...`。
- Linux / WSL：同样可运行这些检查。构建后可用 `./scripts/validate.sh` 对本地环境做隔离验证（脚本保留在开发工作区）。
- macOS：使用 Unix 实现，尚未在真机验证。
