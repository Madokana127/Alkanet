pub(super) mod gemini;
mod request;
mod response;
pub(super) mod stream;
#[cfg(test)]
mod tests;

use anyhow::{bail, Context, Result};
use axum::http::StatusCode;
use reqwest::Url;
use serde_json::{json, Value};
use std::collections::BTreeSet;

use crate::config::{Protocol, Provider};
use crate::stats::Usage;

pub(super) use request::convert_request;
pub(super) use response::convert_response;

#[derive(Default)]
pub(super) struct CustomTools(BTreeSet<String>);

impl CustomTools {
    pub fn from_request(protocol: Protocol, request: &Value) -> Self {
        if protocol != Protocol::OpenaiResponses {
            return Self::default();
        }
        Self(
            request::array(&request["tools"])
                .iter()
                .filter(|tool| tool["type"] == "custom")
                .filter_map(|tool| tool["name"].as_str().map(str::to_owned))
                .collect(),
        )
    }

    fn contains(&self, name: &str) -> bool {
        self.0.contains(name)
    }
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub(super) enum Operation {
    Generate,
    StreamGenerate,
    Count,
    Other,
}

pub(super) struct Endpoint<'a> {
    pub protocol: Protocol,
    pub operation: Operation,
    pub gemini_model: Option<&'a str>,
}

impl<'a> Endpoint<'a> {
    pub fn from_path(path: &'a str) -> Option<Self> {
        use Operation::*;
        use Protocol::*;
        let endpoint = |protocol, operation| Self {
            protocol,
            operation,
            gemini_model: None,
        };
        let (version, rest) = path.strip_prefix('/')?.split_once('/')?;
        if !matches!(version, "v1" | "v1beta" | "v1alpha") {
            return None;
        }
        if let Some((model, action)) = rest
            .strip_prefix("models/")
            .and_then(|s| s.rsplit_once(':'))
        {
            let operation = match action {
                "generateContent" => Generate,
                "streamGenerateContent" => StreamGenerate,
                "countTokens" => Count,
                _ => Other,
            };
            if !model.is_empty() {
                return Some(Self {
                    protocol: Gemini,
                    operation,
                    gemini_model: Some(model),
                });
            }
        }
        Some(match rest {
            "messages" => endpoint(Anthropic, Generate),
            "messages/count_tokens" => endpoint(Anthropic, Count),
            "chat/completions" => endpoint(OpenaiChat, Generate),
            "responses" => endpoint(OpenaiResponses, Generate),
            "responses/input_tokens" => endpoint(OpenaiResponses, Count),
            _ if rest.starts_with("messages/") => endpoint(Anthropic, Other),
            _ if rest.starts_with("responses/") => endpoint(OpenaiResponses, Other),
            _ if rest.starts_with("chat/completions/") => endpoint(OpenaiChat, Other),
            _ if version != "v1" && rest.starts_with("models") => endpoint(Gemini, Other),
            _ => return None,
        })
    }

    pub fn streams(&self, body: &Value) -> bool {
        self.operation == Operation::StreamGenerate || body["stream"].as_bool().unwrap_or(false)
    }
}

pub(super) fn upstream_url(
    provider: &Provider,
    incoming: &Endpoint<'_>,
    path: &str,
    query: &[(String, String)],
    model: &str,
    streaming: bool,
) -> Result<Url> {
    use Operation::*;
    use Protocol::*;
    let cross = provider.protocol != incoming.protocol;
    let model = model.strip_prefix("models/").unwrap_or(model);
    let mut encoded = Url::parse("http://localhost/")?;
    encoded.path_segments_mut().unwrap().push(model);
    let encoded = encoded.path().trim_start_matches('/');
    let operation = incoming.operation;
    let generation = matches!(operation, Generate | StreamGenerate);
    let action = match operation {
        Count => "countTokens",
        _ if streaming => "streamGenerateContent",
        _ => "generateContent",
    };

    let target_path = match (provider.protocol, cross, operation) {
        (Gemini, true, _) => format!("/v1beta/models/{encoded}:{action}"),
        (Gemini, false, _) if incoming.gemini_model.is_some() => {
            let (prefix, _) = path.split_once("/models/").context("Gemini models path")?;
            let (_, original_action) = path.rsplit_once(':').context("Gemini action")?;
            format!("{prefix}/models/{encoded}:{original_action}")
        }
        (_, false, _) => path.to_owned(),
        (Anthropic, _, Count) => "/v1/messages/count_tokens".into(),
        (Anthropic, _, _) => "/v1/messages".into(),
        (OpenaiChat, _, _) => "/v1/chat/completions".into(),
        (OpenaiResponses, _, Count) => "/v1/responses/input_tokens".into(),
        (OpenaiResponses, _, _) => "/v1/responses".into(),
    };

    let mut url = if let Some(endpoint) = provider.endpoint.as_deref().filter(|_| generation) {
        Url::parse(
            &endpoint
                .replace("{model}", encoded)
                .replace("{action}", action),
        )
        .context("invalid provider endpoint")?
    } else {
        let mut base = Url::parse(&provider.base_url).context("invalid provider base_url")?;
        let base_path = base.path().trim_end_matches('/');
        let versions = ["/v1", "/v1beta", "/v1alpha"];
        let suffix = if versions.iter().any(|version| base_path.ends_with(version)) {
            versions
                .iter()
                .find_map(|version| {
                    target_path
                        .strip_prefix(version)
                        .filter(|s| s.starts_with('/'))
                })
                .unwrap_or(&target_path)
        } else {
            &target_path
        };
        base.set_path(&format!("{base_path}{suffix}"));
        base
    };
    if !matches!(url.scheme(), "http" | "https")
        || !url.username().is_empty()
        || url.password().is_some()
        || url.fragment().is_some()
    {
        bail!("provider URL must use HTTP or HTTPS without user information or a fragment");
    }
    if !cross && !query.is_empty() {
        url.query_pairs_mut().extend_pairs(query);
    }
    if cross && provider.protocol == Gemini && streaming {
        url.query_pairs_mut().append_pair("alt", "sse");
    }
    Ok(url)
}

pub(super) fn error_body(
    protocol: Protocol,
    status: StatusCode,
    kind: &str,
    message: &str,
) -> Value {
    match protocol {
        Protocol::Anthropic => json!({"type":"error","error":{"type":kind,"message":message}}),
        Protocol::Gemini => {
            let code = match status.as_u16() {
                400 | 413 => "INVALID_ARGUMENT",
                401 => "UNAUTHENTICATED",
                403 => "PERMISSION_DENIED",
                404 => "NOT_FOUND",
                429 => "RESOURCE_EXHAUSTED",
                501 => "UNIMPLEMENTED",
                502 | 503 => "UNAVAILABLE",
                504 => "DEADLINE_EXCEEDED",
                _ => "INTERNAL",
            };
            json!({"error":{"code":status.as_u16(),"status":code,"message":message}})
        }
        _ => json!({"error":{"message":message,"type":kind,"param":null,"code":null}}),
    }
}

pub(super) fn token_count(protocol: Protocol, value: &Value) -> Option<u64> {
    value[match protocol {
        Protocol::Gemini => "totalTokens",
        _ => "input_tokens",
    }]
    .as_u64()
}

pub(super) fn count_body(protocol: Protocol, count: u64) -> Value {
    match protocol {
        Protocol::Gemini => json!({"totalTokens": count}),
        Protocol::OpenaiResponses => json!({"object":"response.input_tokens","input_tokens":count}),
        _ => json!({"input_tokens": count}),
    }
}

pub(super) fn number(value: &Value) -> u64 {
    value.as_u64().unwrap_or_default()
}

pub(super) fn usage(protocol: Protocol, value: &Value) -> Option<Usage> {
    use Protocol::*;
    let usage = match protocol {
        Gemini => value.get("usageMetadata")?,
        OpenaiResponses => value.get("response").unwrap_or(value).get("usage")?,
        Anthropic => value.get("message").unwrap_or(value).get("usage")?,
        OpenaiChat => value.get("usage")?,
    };
    if !usage.is_object() {
        return None;
    }
    let (input, output, cache_read, cache_create) = match protocol {
        Anthropic => (
            number(&usage["input_tokens"]),
            number(&usage["output_tokens"]),
            number(&usage["cache_read_input_tokens"]),
            number(&usage["cache_creation_input_tokens"]),
        ),
        OpenaiChat => (
            number(&usage["prompt_tokens"]),
            number(&usage["completion_tokens"]),
            number(&usage["prompt_tokens_details"]["cached_tokens"]),
            0,
        ),
        OpenaiResponses => (
            number(&usage["input_tokens"]),
            number(&usage["output_tokens"]),
            number(&usage["input_tokens_details"]["cached_tokens"]),
            0,
        ),
        Gemini => (
            number(&usage["promptTokenCount"]),
            number(&usage["candidatesTokenCount"])
                .saturating_add(number(&usage["thoughtsTokenCount"])),
            number(&usage["cachedContentTokenCount"]),
            0,
        ),
    };
    Some(Usage {
        input,
        output,
        cache_read,
        cache_create,
    })
}

fn usage_for(from: Protocol, to: Protocol, mut usage: Usage) -> Value {
    use Protocol::*;
    if from == Anthropic && to != Anthropic {
        usage.input = usage
            .input
            .saturating_add(usage.cache_read)
            .saturating_add(usage.cache_create);
    }
    if to == Anthropic && from != Anthropic {
        usage.input = usage.input.saturating_sub(usage.cache_read);
    }
    match to {
        Anthropic => json!({"input_tokens":usage.input,"output_tokens":usage.output,
            "cache_read_input_tokens":usage.cache_read,"cache_creation_input_tokens":usage.cache_create}),
        OpenaiChat => json!({"prompt_tokens":usage.input,"completion_tokens":usage.output,
            "total_tokens":usage.input.saturating_add(usage.output),"prompt_tokens_details":{"cached_tokens":usage.cache_read}}),
        OpenaiResponses => json!({"input_tokens":usage.input,"output_tokens":usage.output,
            "total_tokens":usage.input.saturating_add(usage.output),"input_tokens_details":{"cached_tokens":usage.cache_read},
            "output_tokens_details":{"reasoning_tokens":0}}),
        Gemini => json!({"promptTokenCount":usage.input,"candidatesTokenCount":usage.output,
            "totalTokenCount":usage.input.saturating_add(usage.output),"cachedContentTokenCount":usage.cache_read}),
    }
}
