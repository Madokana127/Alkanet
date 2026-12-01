# Alkanet 命令参考（`aknt`）

[English](Command.md) · 简体中文

命令格式为 `aknt <command> [options]`。运行 `aknt` 查看已接入的 Agent 和供应商，运行 `aknt help` 查看完整命令树，或用 `aknt <command> --help` 查看单条命令的选项。

## 状态与配置

| 命令 | 说明 |
|---|---|
| `aknt on` / `aknt off` | 将 Claude Code 接入旧全局路由，或恢复它原来的设置 |
| `aknt status [--check] [--json]` | 查看路由器和密钥库状态；可附带环境自检和 JSON 输出 |
| `aknt use --provider <name> [--model <id>]` | 将 Claude Code 的全局五档切换到同一供应商和模型 |
| `aknt config` | 查看当前配置中的路由和供应商 |
| `aknt config path` | 输出配置文件路径；缺失时创建不含供应商和路由的初始文件 |
| `aknt config edit` | 用 `$EDITOR` 编辑 `config.toml`，保存后校验 |
| `aknt config reset --force` | 用内置初始配置替换 `config.toml` |

## Agent 接入

| 命令 | 说明 |
|---|---|
| `aknt setup` | 打开交互式引导，选择档案名及 Generic、Codex、Claude Code 或 Antigravity CLI（`agy`）模板后连接供应商 |
| `aknt agent <name>` | 查看单个 Agent 的看板。档位只在 Claude Code 看板显示。若档案名与子命令重名，使用 `aknt agent -- <name>` |
| `aknt agent list [--json]` | 查看可用客户端、独立档案配置和最近活动 |
| `aknt agent use --agent <name> --provider <name> [--model <id>]` | 创建或切换指定 Agent 的独立路由 |
| `aknt agent migrate --from <source> --to <target>` | 将路由、默认路由和推理强度复制到新 Agent。用 `default` 作为来源可复制全局路由 |
| `aknt agent endpoint --agent <name>` | 查看 API 地址、默认模型和本地 token 文件位置 |
| `aknt agent on --agent <name>` | 接入指定的 Claude Code 档案。旧档案名 `claude` 不存在时，可从已配置的全局路由创建 |
| `aknt agent off --agent <name>` | 断开当前接入的 Claude Code 档案并恢复之前的设置 |
| `aknt agent run --agent <name> [-- <client-args>...]` | 启动档案对应的 Codex、`agy` 或旧版 Gemini CLI 客户端，`--` 后的参数传给该客户端 |

## 密钥与密钥库

| 命令 | 说明 |
|---|---|
| `aknt key add --provider <name> --stdin` | 从标准输入导入一把或多把密钥 |
| `aknt key add --provider <name> --key <value>` | 从命令行添加一把密钥 |
| `aknt key list --provider <name>` | 列出脱敏密钥；别名为 `ls` |
| `aknt key remove --provider <name> --index <n>` | 按从 1 开始的序号移除一把密钥；别名为 `rm` |
| `aknt key clear --provider <name>` | 清除指定供应商的所有密钥 |
| `aknt key seal` | 将明文 `keys.env` 导入加密密钥库 |
| `aknt key rekey` | 轮换主密钥或切换密钥库模式 |

## 路由器、模型与用量

| 命令 | 说明 |
|---|---|
| `aknt router start` / `stop` / `restart` | 管理 `alkanetd` 进程 |
| `aknt router logs [--lines <count>]` | 查看近期日志，默认 40 行 |
| `aknt models --provider <name>` | 列出供应商提供的模型 |
| `aknt test [--target <router\|all\|provider>]` | 发送测试请求，默认目标为 `router` |
| `aknt stats [--days <count>] [--by <model\|provider\|tier>] [--json]` | 查看用量，默认 7 天。`--by` 选择文本统计维度，JSON 包含完整报告 |
| `aknt stats reset [--force]` | 清空用量统计。`--force` 跳过确认 |
| `aknt completion --shell <bash\|zsh\|fish\|powershell>` | 生成 Shell 补全脚本 |
| `aknt --version` / `aknt version` | 显示已安装版本 |
