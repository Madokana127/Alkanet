use anyhow::{bail, Context, Result};
use serde_json::{json, Value};
use std::sync::atomic::{AtomicU64, Ordering};

use super::gemini::Replay;
use super::request::{argument_object, arguments, array, text};
use super::{usage, usage_for, CustomTools};
use crate::config::Protocol;

#[derive(Clone, Copy, Default, PartialEq, Eq)]
pub(super) enum Finish {
    #[default]
    Stop,
    Length,
    Tool,
    Sequence,
    Filter,
}

impl Finish {
    pub fn from_wire(protocol: Protocol, finish: &str, has_tools: bool) -> Self {
        match finish {
            "max_tokens" | "length" | "MAX_TOKENS" | "max_output_tokens" => Self::Length,
            "tool_calls" | "tool_use" | "function_call" => Self::Tool,
            "stop_sequence" => Self::Sequence,
            "content_filter"
            | "refusal"
            | "SAFETY"
            | "RECITATION"
            | "BLOCKLIST"
            | "PROHIBITED_CONTENT"
            | "SPII"
            | "IMAGE_SAFETY"
            | "IMAGE_PROHIBITED_CONTENT"
            | "MODEL_ARMOR" => Self::Filter,
            "pause_turn" if protocol == Protocol::Anthropic => Self::Stop,
            _ if has_tools => Self::Tool,
            _ => Self::Stop,
        }
    }

    pub fn wire(self, protocol: Protocol) -> &'static str {
        use Finish::*;
        use Protocol::*;
        match (protocol, self) {
            (Anthropic, Length) => "max_tokens",
            (Anthropic, Tool) => "tool_use",
            (Anthropic, Sequence) => "stop_sequence",
            (Anthropic, Filter) => "refusal",
            (Anthropic, Stop) => "end_turn",
            (OpenaiChat, Length) => "length",
            (OpenaiChat, Tool) => "tool_calls",
            (OpenaiChat, Filter) => "content_filter",
            (OpenaiChat, _) => "stop",
            (OpenaiResponses, Length) => "max_output_tokens",
            (OpenaiResponses, Filter) => "content_filter",
            (OpenaiResponses, _) => "completed",
            (Gemini, Length) => "MAX_TOKENS",
            (Gemini, Filter) => "SAFETY",
            (Gemini, _) => "STOP",
        }
    }

    pub fn incomplete(self) -> bool {
        matches!(self, Self::Length | Self::Filter)
    }
}

pub(super) enum Output {
    Text(String),
    Call {
        id: String,
        name: String,
        args: String,
    },
}

impl Output {
    pub fn anthro(&self) -> Result<Value> {
        Ok(match self {
            Self::Text(s) => json!({"type":"text","text":s}),
            Self::Call { id, name, args } => {
                json!({"type":"tool_use","id":id,"name":name,"input":argument_object(args)?})
            }
        })
    }

    pub fn gemini(&self) -> Result<Value> {
        Ok(match self {
            Self::Text(s) => json!({"text":s}),
            Self::Call { id, name, args } => {
                json!({"functionCall":{"id":id,"name":name,"args":argument_object(args)?}})
            }
        })
    }

    pub fn responses(
        &self,
        identity: &Identity,
        index: usize,
        status: &str,
        custom: &CustomTools,
    ) -> Result<Value> {
        Ok(match self {
            Self::Text(s) => {
                json!({"id":identity.item_id(false, index),"type":"message","role":"assistant","status":status,
                "content":[{"type":"output_text","text":s,"annotations":[],"logprobs":[]}]})
            }
            Self::Call {
                id: call_id,
                name,
                args,
            } if custom.contains(name) => {
                let input = if status == "in_progress" {
                    String::new()
                } else {
                    argument_object(args)?["input"]
                        .as_str()
                        .context("Responses custom tool is missing text input")?
                        .to_owned()
                };
                json!({"id":format!("ctc_{}_{index}", identity.id),"type":"custom_tool_call","call_id":call_id,
                    "name":name,"input":input,"status":status})
            }
            Self::Call {
                id: call_id,
                name,
                args,
            } => {
                let args = if status == "in_progress" {
                    ""
                } else if args.is_empty() {
                    "{}"
                } else {
                    args
                };
                json!({"id":identity.item_id(true, index),"type":"function_call",
                    "call_id":call_id,"status":status,"name":name,"arguments":args})
            }
        })
    }
}

pub(super) struct Identity {
    pub id: String,
    pub model: String,
    pub created: i64,
}

impl Identity {
    pub fn new(to: Protocol, model: &str) -> Self {
        static NEXT: AtomicU64 = AtomicU64::new(0);
        let now = chrono::Utc::now();
        let unique = format!(
            "{:x}{:x}",
            now.timestamp_micros(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        );
        let id = match to {
            Protocol::Anthropic => format!("msg_{unique}"),
            Protocol::OpenaiChat => format!("chatcmpl-{unique}"),
            Protocol::OpenaiResponses => format!("resp_{unique}"),
            Protocol::Gemini => unique,
        };
        Self {
            id,
            model: model.into(),
            created: now.timestamp(),
        }
    }

    pub fn item_id(&self, call: bool, index: usize) -> String {
        let prefix = if call { "fc" } else { "msg" };
        format!("{prefix}_{}_{index}", self.id)
    }

    pub fn call_id(&self, index: usize) -> String {
        format!("call_{}_{index}", self.id)
    }

    pub fn responses(&self, status: &str, output: &[Value], usage: Value, finish: Finish) -> Value {
        let incomplete = if status == "incomplete" {
            json!({"reason":finish.wire(Protocol::OpenaiResponses)})
        } else {
            Value::Null
        };
        json!({"id":self.id,"object":"response","created_at":self.created,"status":status,"background":false,
            "model":self.model,"output":output,"usage":usage,"error":null,"incomplete_details":incomplete,
            "instructions":null,"metadata":{},"parallel_tool_calls":true,"tool_choice":"auto","tools":[],
            "text":{"format":{"type":"text"}},"temperature":null,"top_p":null,"truncation":"disabled",
            "max_output_tokens":null,"previous_response_id":null,"reasoning":null})
    }
}

pub(in crate::router) fn convert_response(
    from: Protocol,
    to: Protocol,
    v: &Value,
    model: &str,
    replay: Option<&Replay>,
    custom_tools: &CustomTools,
) -> Result<Value> {
    use Protocol::*;
    let identity = Identity::new(to, model);
    let mut output = Vec::new();
    let finish = match from {
        OpenaiChat => {
            let choice = array(&v["choices"])
                .first()
                .context("Chat Completions response is missing choices")?;
            let msg = &choice["message"];
            if !msg.is_object() {
                bail!("Chat Completions response is missing a message");
            }
            if let Some(s) = msg["content"].as_str().or(msg["refusal"].as_str()) {
                output.push(Output::Text(s.into()));
            }
            for call in array(&msg["tool_calls"]) {
                let id = call["id"]
                    .as_str()
                    .filter(|s| !s.is_empty())
                    .context("tool call is missing an ID")?;
                let name = call["function"]["name"]
                    .as_str()
                    .context("tool call is missing a function name")?;
                output.push(Output::Call {
                    id: id.into(),
                    name: name.into(),
                    args: arguments(&call["function"]["arguments"]),
                });
            }
            text(&choice["finish_reason"])
        }
        Anthropic => {
            let blocks = v["content"]
                .as_array()
                .context("Anthropic response is missing content")?;
            for block in blocks {
                match text(&block["type"]) {
                    "text" => output.push(Output::Text(text(&block["text"]).into())),
                    "tool_use" => output.push(Output::Call {
                        id: text(&block["id"]).into(),
                        name: text(&block["name"]).into(),
                        args: arguments(&block["input"]),
                    }),
                    "thinking" | "redacted_thinking" => {}
                    kind => bail!("unsupported Anthropic response block: {kind}"),
                }
            }
            text(&v["stop_reason"])
        }
        OpenaiResponses => {
            if v["status"] == "failed" || v["status"] == "cancelled" || v["error"].is_object() {
                bail!("Responses upstream did not complete generation");
            }
            let items = v["output"]
                .as_array()
                .context("Responses payload is missing output")?;
            for item in items {
                match text(&item["type"]) {
                    "message" => {
                        for part in array(&item["content"]) {
                            if let Some(s) = part["text"].as_str().or(part["refusal"].as_str()) {
                                output.push(Output::Text(s.into()));
                            }
                        }
                    }
                    "function_call" => output.push(Output::Call {
                        id: text(&item["call_id"]).into(),
                        name: text(&item["name"]).into(),
                        args: arguments(&item["arguments"]),
                    }),
                    "reasoning" | "configuration_update" => {}
                    kind => bail!("unsupported Responses output item: {kind}"),
                }
            }
            text(&v["incomplete_details"]["reason"])
        }
        Gemini => {
            let candidate = array(&v["candidates"]).first();
            if let Some(candidate) = candidate {
                for part in array(&candidate["content"]["parts"]) {
                    if part["thought"] == true {
                        continue;
                    }
                    if let Some(s) = part["text"].as_str() {
                        output.push(Output::Text(s.into()));
                    } else if let Some(call) = part.get("functionCall") {
                        let id = identity.call_id(output.len());
                        if let Some(replay) = replay {
                            replay.save(&id, call, part);
                        }
                        output.push(Output::Call {
                            id,
                            name: text(&call["name"]).into(),
                            args: arguments(&call["args"]),
                        });
                    } else if part.get("thoughtSignature").is_none() {
                        bail!("unsupported Gemini response part");
                    }
                }
                text(&candidate["finishReason"])
            } else if v["promptFeedback"]["blockReason"].is_string() {
                "SAFETY"
            } else {
                bail!("Gemini response is missing candidates");
            }
        }
    };
    let finish = Finish::from_wire(
        from,
        finish,
        output.iter().any(|o| matches!(o, Output::Call { .. })),
    );
    let usage = usage(from, v)
        .map(|u| usage_for(from, to, u))
        .unwrap_or(Value::Null);
    Ok(match to {
        Anthropic => {
            let content = output
                .iter()
                .map(Output::anthro)
                .collect::<Result<Vec<_>>>()?;
            json!({"id":identity.id,"type":"message","role":"assistant","model":model,"content":content,
                "stop_reason":finish.wire(to),"stop_sequence":v["stop_sequence"],"usage":usage})
        }
        OpenaiChat => {
            let mut answer = String::new();
            let mut tools = Vec::new();
            for part in output {
                match part {
                    Output::Text(s) => answer.push_str(&s),
                    Output::Call { id, name, args } => tools.push(json!({"id":id,"type":"function","function":{"name":name,"arguments":args}})),
                }
            }
            let mut message = json!({"role":"assistant","content":answer});
            if !tools.is_empty() {
                if answer.is_empty() {
                    message["content"] = Value::Null;
                }
                message["tool_calls"] = json!(tools);
            }
            json!({"id":identity.id,"object":"chat.completion","created":identity.created,"model":model,
                "choices":[{"index":0,"message":message,"finish_reason":finish.wire(to)}],"usage":usage})
        }
        OpenaiResponses => {
            let status = if finish.incomplete() {
                "incomplete"
            } else {
                "completed"
            };
            let items = output
                .iter()
                .enumerate()
                .map(|(i, part)| part.responses(&identity, i, status, custom_tools))
                .collect::<Result<Vec<_>>>()?;
            identity.responses(status, &items, usage, finish)
        }
        Gemini => {
            let parts = output
                .iter()
                .map(Output::gemini)
                .collect::<Result<Vec<_>>>()?;
            json!({"responseId":identity.id,"modelVersion":model,"candidates":[{"index":0,
                "content":{"role":"model","parts":parts},"finishReason":finish.wire(to)}],"usageMetadata":usage})
        }
    })
}
