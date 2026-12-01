use anyhow::{bail, Context, Result};
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fs;
use std::path::Path;

use crate::fsutil;
use crate::paths::Paths;

/// 档位是 Claude Code 的硬契约，新增档位需要同步 Claude 侧环境变量。
pub const TIERS: [&str; 5] = ["fable", "opus", "sonnet", "haiku", "subagent"];

/// 默认配置内嵌进二进制。
pub const DEFAULT_CONFIG_TOML: &str = include_str!("../config/config.toml");

#[cfg_attr(not(test), allow(dead_code))]
pub fn is_tier(tier: &str) -> bool {
    TIERS.contains(&tier)
}

fn default_listen() -> String {
    "127.0.0.1:8788".into()
}
fn default_tier() -> String {
    "sonnet".into()
}
fn default_effort() -> String {
    "high".into()
}

#[derive(Serialize, Deserialize, Clone, Debug, PartialEq, Eq)]
pub struct Route {
    pub provider: String,
    pub model: String,
}

#[derive(Serialize, Deserialize, Clone, Debug)]
pub struct Retry {
    #[serde(default = "default_attempts")]
    pub attempts: u32,
    #[serde(default = "default_backoff")]
    pub backoff_ms: u64,
    #[serde(default = "default_response_timeout", alias = "timeout_ms")]
    pub response_timeout_ms: u64,
    #[serde(default = "default_connect_timeout")]
    pub connect_timeout_ms: u64,
    #[serde(default = "default_retry_on")]
    pub retry_on: Vec<u16>,
}

impl Default for Retry {
    fn default() -> Self {
        Self {
            attempts: default_attempts(),
            backoff_ms: default_backoff(),
            response_timeout_ms: default_response_timeout(),
            connect_timeout_ms: default_connect_timeout(),
            retry_on: default_retry_on(),
        }
    }
}

fn default_attempts() -> u32 {
    3
}
fn default_backoff() -> u64 {
    400
}
fn default_response_timeout() -> u64 {
    120_000
}
fn default_connect_timeout() -> u64 {
    15_000
}
fn default_retry_on() -> Vec<u16> {
    vec![401, 403, 408, 429, 500, 502, 503, 504]
}

#[derive(Serialize, Deserialize, Clone, Debug)]
pub struct RoutesConfig {
    #[serde(default = "default_listen")]
    pub listen: String,
    #[serde(default = "default_tier")]
    pub default: String,
    #[serde(default = "default_effort")]
    pub effort: String,
    #[serde(default)]
    pub retry: Retry,
    #[serde(default)]
    pub routes: BTreeMap<String, Route>,
    #[serde(default)]
    pub agents: BTreeMap<String, Agent>,
}

impl Default for RoutesConfig {
    fn default() -> Self {
        Self {
            listen: default_listen(),
            default: default_tier(),
            effort: default_effort(),
            retry: Retry::default(),
            routes: BTreeMap::new(),
            agents: BTreeMap::new(),
        }
    }
}

pub type Providers = BTreeMap<String, Provider>;

#[derive(Serialize, Deserialize, Clone, Debug)]
pub struct Agent {
    #[serde(default = "default_tier")]
    pub default: String,
    #[serde(default = "default_effort")]
    pub effort: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub template: String,
    pub routes: BTreeMap<String, Route>,
}

impl Agent {
    pub fn uses_claude_tiers(&self, name: &str) -> bool {
        self.template == "claude" || (self.template.is_empty() && name == "claude")
    }
}

#[derive(Serialize, Deserialize, Clone, Copy, Debug, Default, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Protocol {
    #[default]
    Anthropic,
    OpenaiChat,
    OpenaiResponses,
    Gemini,
}

#[derive(Serialize, Deserialize, Clone, Debug, Default)]
pub struct Provider {
    #[serde(default)]
    pub label: Option<String>,
    #[serde(default)]
    pub base_url: String,
    #[serde(default)]
    pub endpoint: Option<String>,
    #[serde(default)]
    pub protocol: Protocol,
    #[serde(default)]
    pub key_env: Option<String>,
    #[serde(default)]
    pub key_env_pool: Option<String>,
    #[serde(default)]
    pub default_model: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub model: Option<String>,
    #[serde(default)]
    pub models: Vec<String>,
    #[serde(default)]
    pub auth: Option<String>,
    #[serde(default)]
    pub note: Option<String>,
}

impl Provider {
    #[cfg_attr(not(test), allow(dead_code))]
    pub fn default_model(&self) -> String {
        self.default_model
            .as_ref()
            .filter(|model| !model.is_empty())
            .or_else(|| self.model.as_ref().filter(|model| !model.is_empty()))
            .or_else(|| self.models.first())
            .cloned()
            .unwrap_or_default()
    }

    pub fn pool_var(&self) -> Option<String> {
        if let Some(pool) = self.key_env_pool.as_ref().filter(|pool| !pool.is_empty()) {
            return Some(pool.clone());
        }
        self.key_env
            .as_ref()
            .filter(|var| !var.is_empty())
            .map(|var| {
                var.strip_suffix("_KEY")
                    .map(|stem| format!("{stem}_KEYS"))
                    .unwrap_or_else(|| format!("{var}_KEYS"))
            })
    }

    pub fn auth(&self) -> &str {
        match self.auth.as_deref().filter(|auth| !auth.is_empty()) {
            Some("x_api_key") => "x-api-key",
            Some(auth) => auth,
            None if self.protocol == Protocol::Gemini => "x-goog-api-key",
            None => "bearer",
        }
    }
}

/// 统一 TOML 配置结构。
#[derive(Serialize, Deserialize, Clone, Debug, Default)]
pub struct AppConfig {
    #[serde(default = "default_listen")]
    pub listen: String,
    #[serde(default = "default_tier")]
    pub default: String,
    #[serde(default = "default_effort")]
    pub effort: String,
    #[serde(default)]
    pub retry: Retry,
    #[serde(default)]
    pub routes: BTreeMap<String, Route>,
    #[serde(default)]
    pub providers: Providers,
    #[serde(default)]
    pub agents: BTreeMap<String, Agent>,
}

impl AppConfig {
    pub fn split(&self) -> (RoutesConfig, Providers) {
        (
            RoutesConfig {
                listen: self.listen.clone(),
                default: self.default.clone(),
                effort: self.effort.clone(),
                retry: self.retry.clone(),
                routes: self.routes.clone(),
                agents: self.agents.clone(),
            },
            self.providers.clone(),
        )
    }
}

fn valid_route_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 64
        && !name.starts_with('-')
        && name
            .bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-' || c == b'_')
}

fn validate_agents(agents: &BTreeMap<String, Agent>) -> Result<()> {
    for (name, agent) in agents {
        if name == "default" || !valid_route_name(name) {
            bail!("invalid agent name: {name:?}");
        }
        if !matches!(
            agent.template.as_str(),
            "" | "generic" | "codex" | "claude" | "agy" | "gemini"
        ) {
            bail!("unknown template for agent {name}: {:?}", agent.template);
        }
        if !agent.routes.contains_key(&agent.default) {
            bail!(
                "agent {name} has no route named {} for its default",
                agent.default
            );
        }
        for route in agent.routes.keys() {
            if !valid_route_name(route) {
                bail!("invalid route name for agent {name}: {route:?}");
            }
        }
    }
    Ok(())
}

/// 读取生效配置：优先 `config.toml`，若不存在则兼容读取旧版 `routes.json` + `providers.json`。
pub fn load_effective(paths: &Paths) -> Result<(RoutesConfig, Providers)> {
    if paths.config.is_file() {
        let text = fs::read_to_string(&paths.config)
            .with_context(|| format!("read {}", paths.config.display()))?;
        let cfg: AppConfig = toml::from_str(&text)
            .with_context(|| format!("invalid TOML configuration in {}", paths.config.display()))?;
        validate_agents(&cfg.agents)?;
        return Ok(cfg.split());
    }
    let routes = load_routes(&paths.routes)?;
    let providers = load_providers(&paths.providers)?;
    Ok((routes, providers))
}

pub fn load_routes(path: &Path) -> Result<RoutesConfig> {
    let text = fs::read_to_string(path).with_context(|| format!("read {}", path.display()))?;
    let cfg: RoutesConfig = serde_json::from_str(&text)
        .with_context(|| format!("invalid route configuration in {}", path.display()))?;
    validate_agents(&cfg.agents)?;
    Ok(cfg)
}

pub fn load_providers(path: &Path) -> Result<Providers> {
    let text = fs::read_to_string(path).with_context(|| format!("read {}", path.display()))?;
    let providers: Providers = serde_json::from_str(&text)
        .with_context(|| format!("invalid provider configuration in {}", path.display()))?;
    Ok(providers)
}

pub fn require_provider<'a>(providers: &'a Providers, name: &str) -> Result<&'a Provider> {
    providers.get(name).ok_or_else(|| {
        anyhow::anyhow!(
            "unknown provider: {name} (available: {})",
            providers.keys().cloned().collect::<Vec<_>>().join(", ")
        )
    })
}

/// 若 `config.toml` 与旧版 JSON 都不存在，写入带注释的默认 `config.toml`。
pub fn ensure_defaults(paths: &Paths) -> Result<()> {
    paths.ensure().context("create ALKANET_HOME")?;
    if !paths.config.exists() && !paths.routes.exists() {
        fsutil::write_atomic(&paths.config, DEFAULT_CONFIG_TOML.as_bytes(), 0o600)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn embedded_toml_has_no_preconfigured_routes() {
        let cfg: AppConfig = toml::from_str(DEFAULT_CONFIG_TOML).expect("config.toml");
        assert!(is_tier(&cfg.default));
        assert!(cfg.providers.is_empty());
        assert!(cfg.routes.is_empty());
        assert!(cfg.agents.is_empty());
    }

    #[test]
    fn legacy_provider_fields_still_parse() {
        let raw = r#"{"kimi":{"base_url":"https://x","key_env":"KIMI_API_KEY","model":"kimi-k3"}}"#;
        let providers: Providers = serde_json::from_str(raw).unwrap();
        let kimi = &providers["kimi"];
        assert_eq!(kimi.default_model(), "kimi-k3");
        assert_eq!(kimi.pool_var().as_deref(), Some("KIMI_API_KEYS"));
    }

    #[test]
    fn legacy_timeout_key_is_accepted() {
        let raw = r#"{"listen":"127.0.0.1:1","timeout_ms":9000}"#;
        let retry: Retry = serde_json::from_str(raw).unwrap();
        assert_eq!(retry.response_timeout_ms, 9000);
    }
}
