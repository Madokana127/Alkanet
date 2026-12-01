use anyhow::{bail, Context, Result};
use serde_json::{json, Value};
use std::collections::BTreeMap;

use super::Operation;
use crate::config::Protocol;

pub(super) fn array(value: &Value) -> &[Value] {
    value.as_array().map(Vec::as_slice).unwrap_or_default()
}

pub(super) fn text(value: &Value) -> &str {
    value.as_str().unwrap_or_default()
}

pub(super) fn arguments(value: &Value) -> String {
    value.as_str().map(str::to_owned).unwrap_or_else(|| {
        if value.is_null() {
            "{}".into()
        } else {
            value.to_string()
        }
    })
}

pub(super) fn argument_object(value: &str) -> Result<Value> {
    let parsed: Value = serde_json::from_str(value).context("tool arguments are not valid JSON")?;
    if !parsed.is_object() {
        bail!("tool arguments must be a JSON object");
    }
    Ok(parsed)
}

enum Part {
    Text(String),
    Image(String),
    Call {
        id: String,
        name: String,
        args: String,
    },
    Result {
        id: String,
        name: String,
        output: Value,
        failed: bool,
    },
}

struct Turn {
    role: String,
    parts: Vec<Part>,
}

struct Tool {
    name: String,
    description: String,
    schema: Value,
}

#[derive(Default)]
enum Choice {
    #[default]
    Auto,
    None,
    Required(Vec<String>),
}

#[derive(Default)]
struct Prompt {
    system: Vec<String>,
    turns: Vec<Turn>,
    tools: Vec<Tool>,
    choice: Choice,
    max: Option<u64>,
    temperature: Option<Value>,
    top_p: Option<Value>,
    top_k: Option<Value>,
    stop: Option<Value>,
    parallel: Option<bool>,
}

pub(in crate::router) fn convert_request(
    from: Protocol,
    to: Protocol,
    value: &Value,
    model: &str,
    operation: Operation,
    stream: bool,
) -> Result<Value> {
    if !value.is_object() {
        bail!("request body must be a JSON object");
    }
    Prompt::decode(from, value)?.encode(to, model, operation, stream)
}

fn data_url(mime: &str, data: &str) -> String {
    format!("data:{mime};base64,{data}")
}

fn image_source(url: &str, to: Protocol) -> Value {
    let inline = url
        .strip_prefix("data:")
        .and_then(|v| v.split_once(";base64,"));
    match (to, inline) {
        (Protocol::Anthropic, Some((media, data))) => {
            json!({"type":"base64","media_type":media,"data":data})
        }
        (Protocol::Anthropic, None) => json!({"type":"url","url":url}),
        (Protocol::Gemini, Some((mime, data))) => {
            json!({"inlineData":{"mimeType":mime,"data":data}})
        }
        (Protocol::Gemini, None) => json!({"fileData":{"fileUri":url}}),
        (Protocol::OpenaiChat, _) => json!({"type":"image_url","image_url":{"url":url}}),
        (Protocol::OpenaiResponses, _) => {
            json!({"type":"input_image","image_url":url,"detail":"auto"})
        }
    }
}

fn plain_output(value: &Value) -> String {
    if let Some(s) = value.as_str() {
        return s.into();
    }
    if let Some(parts) = value.as_array() {
        if parts.iter().all(|part| part["text"].is_string()) {
            return parts
                .iter()
                .map(|part| text(&part["text"]))
                .collect::<Vec<_>>()
                .join("\n");
        }
    }
    value.to_string()
}

fn has_contents(value: &Value) -> bool {
    !value.is_null() && value.as_str() != Some("") && !value.as_array().is_some_and(Vec::is_empty)
}

impl Prompt {
    fn decode(from: Protocol, v: &Value) -> Result<Self> {
        use Protocol::*;
        let mut prompt = Self::default();
        let mut pending = BTreeMap::new();
        match from {
            Anthropic | OpenaiChat => {
                if from == Anthropic {
                    prompt.add_system(&v["system"])?;
                } else if v["n"].as_u64().unwrap_or(1) != 1 {
                    bail!("cross-protocol conversion supports one candidate (n = 1)");
                }
                for message in array(&v["messages"]) {
                    let role = text(&message["role"]);
                    if matches!(role, "system" | "developer") {
                        prompt.add_system(&message["content"])?;
                        continue;
                    }
                    let mut parts = Vec::new();
                    if role == "tool" {
                        parts.push(Part::Result {
                            id: text(&message["tool_call_id"]).into(),
                            name: String::new(),
                            output: message["content"].clone(),
                            failed: false,
                        });
                    } else {
                        decode_parts(from, &message["content"], &mut parts, &mut pending)?;
                        if message["function_call"].is_object() {
                            bail!("use tool_calls instead of the legacy function_call for cross-protocol conversion");
                        }
                        for item in array(&message["tool_calls"]) {
                            if item["type"] != "function" {
                                bail!("cross-protocol conversion requires function tool calls");
                            }
                            parts.push(Part::Call {
                                id: text(&item["id"]).into(),
                                name: text(&item["function"]["name"]).into(),
                                args: arguments(&item["function"]["arguments"]),
                            });
                        }
                    }
                    prompt.add_turn(role, parts)?;
                }
                prompt.max = v["max_completion_tokens"]
                    .as_u64()
                    .or(v["max_tokens"].as_u64());
                prompt.temperature = v.get("temperature").cloned();
                prompt.top_p = v.get("top_p").cloned();
                prompt.top_k = v.get("top_k").cloned();
                prompt.stop = v
                    .get(if from == Anthropic {
                        "stop_sequences"
                    } else {
                        "stop"
                    })
                    .cloned();
                prompt.parallel = if from == Anthropic {
                    v["tool_choice"]["disable_parallel_tool_use"]
                        .as_bool()
                        .map(|v| !v)
                } else {
                    v["parallel_tool_calls"].as_bool()
                };
            }
            OpenaiResponses => {
                for field in ["previous_response_id", "conversation", "prompt"] {
                    if has_contents(&v[field]) {
                        bail!("Responses {field} requires a Responses upstream; send the full input history for cross-protocol conversion");
                    }
                }
                if v["background"] == true {
                    bail!("Responses background mode requires a Responses upstream");
                }
                prompt.add_system(&v["instructions"])?;
                if let Some(s) = v["input"].as_str() {
                    prompt.add_turn("user", vec![Part::Text(s.into())])?;
                }
                for item in array(&v["input"]) {
                    match item["type"].as_str().unwrap_or("message") {
                        "reasoning" | "configuration_update" => {} // 私有/加密的推理历史不可跨供应商复用。
                        "function_call" => prompt.add_turn(
                            "assistant",
                            vec![Part::Call {
                                id: text(&item["call_id"]).into(),
                                name: text(&item["name"]).into(),
                                args: arguments(&item["arguments"]),
                            }],
                        )?,
                        "custom_tool_call" => prompt.add_turn(
                            "assistant",
                            vec![Part::Call {
                                id: text(&item["call_id"]).into(),
                                name: text(&item["name"]).into(),
                                args: json!({"input":text(&item["input"])}).to_string(),
                            }],
                        )?,
                        "function_call_output" | "custom_tool_call_output" => prompt.add_turn(
                            "tool",
                            vec![Part::Result {
                                id: text(&item["call_id"]).into(),
                                name: String::new(),
                                output: item["output"].clone(),
                                failed: false,
                            }],
                        )?,
                        "message" => {
                            let role = text(&item["role"]);
                            if matches!(role, "system" | "developer") {
                                prompt.add_system(&item["content"])?;
                            } else {
                                let mut parts = Vec::new();
                                decode_parts(from, &item["content"], &mut parts, &mut pending)?;
                                prompt.add_turn(role, parts)?;
                            }
                        }
                        kind => bail!("unsupported Responses input type for cross-protocol conversion: {kind}"),
                    }
                }
                prompt.max = v["max_output_tokens"].as_u64();
                prompt.temperature = v.get("temperature").cloned();
                prompt.top_p = v.get("top_p").cloned();
                prompt.parallel = v["parallel_tool_calls"].as_bool();
            }
            Gemini => {
                let request = v.get("generateContentRequest").unwrap_or(v);
                prompt.add_system(&request["systemInstruction"]["parts"])?;
                for entry in array(&request["contents"]) {
                    let role = match entry["role"].as_str().unwrap_or("user") {
                        "model" => "assistant",
                        other => other,
                    };
                    let mut parts = Vec::new();
                    decode_parts(from, &entry["parts"], &mut parts, &mut pending)?;
                    prompt.add_turn(role, parts)?;
                }
                let cfg = &request["generationConfig"];
                if cfg["candidateCount"].as_u64().unwrap_or(1) != 1 {
                    bail!("cross-protocol conversion supports one candidate (candidateCount = 1)");
                }
                if has_contents(&request["cachedContent"]) {
                    bail!("Gemini cachedContent requires a Gemini upstream");
                }
                prompt.max = cfg["maxOutputTokens"].as_u64();
                prompt.temperature = cfg.get("temperature").cloned();
                prompt.top_p = cfg.get("topP").cloned();
                prompt.top_k = cfg.get("topK").cloned();
                prompt.stop = cfg.get("stopSequences").cloned();
            }
        }
        let v = v
            .get("generateContentRequest")
            .filter(|_| from == Gemini)
            .unwrap_or(v);
        prompt.read_tools(from, v)?;
        Ok(prompt)
    }

    fn add_system(&mut self, value: &Value) -> Result<()> {
        if let Some(s) = value.as_str() {
            self.system.push(s.into());
        } else {
            for block in array(value) {
                self.system.push(
                    block["text"]
                        .as_str()
                        .context("cross-protocol conversion requires text system prompts")?
                        .into(),
                );
            }
        }
        Ok(())
    }

    fn add_turn(&mut self, role: &str, parts: Vec<Part>) -> Result<()> {
        let role = match role {
            "user" | "tool" => "user",
            "assistant" => "assistant",
            other => bail!("unsupported message role for cross-protocol conversion: {other}"),
        };
        if !parts.is_empty() {
            match self.turns.last_mut() {
                Some(last) if last.role == role => last.parts.extend(parts),
                _ => self.turns.push(Turn {
                    role: role.into(),
                    parts,
                }),
            }
        }
        Ok(())
    }

    fn read_tools(&mut self, from: Protocol, v: &Value) -> Result<()> {
        use Protocol::*;
        let choice = &v["tool_choice"];
        for item in array(&v["tools"]) {
            match from {
                Gemini => {
                    let declarations = item["functionDeclarations"].as_array().context(
                        "cross-protocol conversion requires Gemini functionDeclarations",
                    )?;
                    if item.as_object().is_some_and(|obj| obj.len() != 1) {
                        bail!(
                            "cross-protocol conversion supports only Gemini functionDeclarations"
                        );
                    }
                    for tool in declarations {
                        self.tools
                            .push(Tool::read(tool, "parametersJsonSchema", "parameters")?);
                    }
                }
                Anthropic if item["input_schema"].is_object() => {
                    self.tools
                        .push(Tool::read(item, "input_schema", "input_schema")?)
                }
                OpenaiChat if item["type"] == "function" => {
                    self.tools
                        .push(Tool::read(&item["function"], "parameters", "parameters")?)
                }
                OpenaiResponses if item["type"] == "function" => {
                    self.tools
                        .push(Tool::read(item, "parameters", "parameters")?)
                }
                OpenaiResponses if item["type"] == "custom" => {
                    let mut tool = Tool::read(item, "parameters", "parameters")?;
                    tool.description
                        .push_str("\nPass the complete raw text as the input field.");
                    tool.schema = json!({"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false});
                    self.tools.push(tool);
                }
                _ => bail!("cross-protocol conversion requires client-side tools"),
            }
        }
        let mode = if from == Gemini {
            text(&v["toolConfig"]["functionCallingConfig"]["mode"])
        } else {
            choice.as_str().unwrap_or(text(&choice["type"]))
        };
        self.choice = match mode {
            "none" | "NONE" => Choice::None,
            "any" | "required" | "ANY" => Choice::Required(
                array(&v["toolConfig"]["functionCallingConfig"]["allowedFunctionNames"])
                    .iter()
                    .filter_map(Value::as_str)
                    .map(str::to_owned)
                    .collect(),
            ),
            "tool" | "function" | "custom" => {
                let name = choice["name"]
                    .as_str()
                    .or(choice["function"]["name"].as_str())
                    .filter(|s| !s.is_empty())
                    .context("tool selection is missing a name")?;
                Choice::Required(vec![name.into()])
            }
            "" | "auto" | "AUTO" | "VALIDATED" | "MODE_UNSPECIFIED" => Choice::Auto,
            _ => bail!("unsupported tool choice for cross-protocol conversion: {mode}"),
        };
        Ok(())
    }

    fn encode(
        self,
        to: Protocol,
        model: &str,
        operation: Operation,
        stream: bool,
    ) -> Result<Value> {
        use Protocol::*;
        let count = operation == Operation::Count;
        let mut v = match to {
            Anthropic => json!({"model":model,"messages":[]}),
            OpenaiChat => json!({"model":model,"messages":[]}),
            OpenaiResponses => json!({"model":model,"input":[]}),
            Gemini => json!({"contents":[]}),
        };
        let system = self.system.join("\n\n");
        if !system.is_empty() {
            match to {
                Anthropic => v["system"] = json!(system),
                OpenaiChat => v["messages"] = json!([{"role":"system","content":system}]),
                OpenaiResponses => v["instructions"] = json!(system),
                Gemini => v["systemInstruction"] = json!({"parts":[{"text":system}]}),
            }
        }
        let mut names = BTreeMap::new();
        let field = match to {
            OpenaiResponses => "input",
            Gemini => "contents",
            _ => "messages",
        };
        let turns = v[field].as_array_mut().unwrap();
        for turn in self.turns {
            turn.encode(to, turns, &mut names)?;
        }
        if !self.tools.is_empty() {
            let tools: Vec<_> = self.tools.iter().map(|tool| tool.encode(to)).collect();
            v["tools"] = if to == Gemini {
                json!([{"functionDeclarations":tools}])
            } else {
                json!(tools)
            };
            self.choice.encode(to, &mut v, self.parallel)?;
        }
        if count {
            return if to == Gemini {
                Ok(
                    json!({"generateContentRequest":{"model":format!("models/{}", model.trim_start_matches("models/")),
                    "contents":v["contents"],"systemInstruction":v.get("systemInstruction"),"tools":v.get("tools")}}),
                )
            } else {
                Ok(v)
            };
        }
        if to != Gemini {
            v["stream"] = json!(stream);
        }
        if to == OpenaiResponses {
            v["store"] = json!(false);
        }
        if to == OpenaiChat && stream {
            v["stream_options"] = json!({"include_usage":true});
        }
        let max_key = match to {
            Anthropic => "max_tokens",
            OpenaiChat => "max_completion_tokens",
            OpenaiResponses => "max_output_tokens",
            Gemini => "maxOutputTokens",
        };
        let config = if to == Gemini {
            v["generationConfig"] = json!({});
            &mut v["generationConfig"]
        } else {
            &mut v
        };
        if let Some(max) = self.max.or((to == Anthropic).then_some(4096)) {
            config[max_key] = json!(max);
        }
        if let Some(temp) = self.temperature {
            config["temperature"] = temp;
        }
        if let Some(p) = self.top_p {
            config[if to == Gemini { "topP" } else { "top_p" }] = p;
        }
        if let Some(k) = self.top_k {
            match to {
                Gemini => config["topK"] = k,
                Anthropic => config["top_k"] = k,
                _ => {}
            }
        }
        if let Some(mut stop) = self.stop {
            if stop.is_string() && to != OpenaiChat {
                stop = json!([stop]);
            }
            match to {
                Gemini => config["stopSequences"] = stop,
                Anthropic => config["stop_sequences"] = stop,
                OpenaiChat => config["stop"] = stop,
                OpenaiResponses => {}
            }
        }
        Ok(v)
    }
}

fn decode_parts(
    from: Protocol,
    content: &Value,
    out: &mut Vec<Part>,
    pending: &mut BTreeMap<String, Vec<String>>,
) -> Result<()> {
    if let Some(s) = content.as_str() {
        if !s.is_empty() {
            out.push(Part::Text(s.into()));
        }
        return Ok(());
    }
    for block in array(content) {
        if from == Protocol::Gemini {
            if block["thought"] == true
                || (block.as_object().is_some_and(|m| m.len() == 1)
                    && block.get("thoughtSignature").is_some())
            {
                continue;
            }
            if let Some(s) = block["text"].as_str() {
                out.push(Part::Text(s.into()));
            } else if let Some(data) = block.get("inlineData") {
                out.push(Part::Image(data_url(
                    text(&data["mimeType"]),
                    text(&data["data"]),
                )));
            } else if let Some(data) = block.get("fileData") {
                out.push(Part::Image(text(&data["fileUri"]).into()));
            } else if let Some(call) = block.get("functionCall") {
                let name = text(&call["name"]);
                let ordinal = pending.entry(name.into()).or_default();
                let id = call["id"]
                    .as_str()
                    .map(str::to_owned)
                    .unwrap_or_else(|| format!("call_gemini_{name}_{}", ordinal.len()));
                ordinal.push(id.clone());
                out.push(Part::Call {
                    id,
                    name: name.into(),
                    args: arguments(&call["args"]),
                });
            } else if let Some(result) = block.get("functionResponse") {
                let name = text(&result["name"]);
                let ids = pending.entry(name.into()).or_default();
                let id = result["id"]
                    .as_str()
                    .map(str::to_owned)
                    .or_else(|| ids.iter().find(|id| !id.is_empty()).cloned())
                    .context("Gemini functionResponse has no matching functionCall")?;
                if let Some(found) = ids.iter_mut().find(|candidate| **candidate == id) {
                    found.clear();
                }
                out.push(Part::Result {
                    id,
                    name: name.into(),
                    output: result["response"].clone(),
                    failed: result["response"].get("error").is_some(),
                });
            } else {
                bail!("unsupported Gemini part for cross-protocol conversion");
            }
            continue;
        }
        match text(&block["type"]) {
            "text" | "input_text" | "output_text" => {
                out.push(Part::Text(text(&block["text"]).into()))
            }
            "refusal" => out.push(Part::Text(text(&block["refusal"]).into())),
            "thinking" | "redacted_thinking" => {}
            "image" => {
                let source = &block["source"];
                let url = match source["type"].as_str() {
                    Some("url") => text(&source["url"]).into(),
                    Some("base64") => data_url(text(&source["media_type"]), text(&source["data"])),
                    _ => bail!("unsupported Anthropic image source for cross-protocol conversion"),
                };
                out.push(Part::Image(url));
            }
            "image_url" => out.push(Part::Image(text(&block["image_url"]["url"]).into())),
            "input_image" => out.push(Part::Image(
                block["image_url"]
                    .as_str()
                    .context("cross-protocol image input requires a URL or data URL")?
                    .into(),
            )),
            "tool_use" => out.push(Part::Call {
                id: text(&block["id"]).into(),
                name: text(&block["name"]).into(),
                args: arguments(&block["input"]),
            }),
            "tool_result" => out.push(Part::Result {
                id: text(&block["tool_use_id"]).into(),
                name: String::new(),
                output: block["content"].clone(),
                failed: block["is_error"] == true,
            }),
            kind => bail!("unsupported content type for cross-protocol conversion: {kind}"),
        }
    }
    Ok(())
}

impl Turn {
    fn encode(
        self,
        to: Protocol,
        out: &mut Vec<Value>,
        names: &mut BTreeMap<String, String>,
    ) -> Result<()> {
        use Protocol::*;
        let mut content = Vec::new();
        let mut chat_calls = Vec::new();
        let role = if self.role == "assistant" && to == Gemini {
            "model"
        } else {
            &self.role
        };
        for part in self.parts {
            match part {
                Part::Text(s) => content.push(match to {
                    Gemini => json!({"text":s}),
                    OpenaiResponses if role == "assistant" => {
                        json!({"type":"output_text","text":s,"annotations":[]})
                    }
                    OpenaiResponses => json!({"type":"input_text","text":s}),
                    _ => json!({"type":"text","text":s}),
                }),
                Part::Image(url) => content.push(if to == Anthropic {
                    json!({"type":"image","source":image_source(&url, to)})
                } else {
                    image_source(&url, to)
                }),
                Part::Call { id, name, args } => {
                    names.insert(id.clone(), name.clone());
                    match to {
                        Anthropic => content.push(json!({"type":"tool_use","id":id,"name":name,"input":argument_object(&args)?})),
                        Gemini => content.push(json!({"functionCall":{"id":id,"name":name,"args":argument_object(&args)?}})),
                        OpenaiChat => chat_calls.push(json!({"id":id,"type":"function","function":{"name":name,"arguments":args}})),
                        OpenaiResponses => {
                            flush_message(out, &mut content, to, role);
                            out.push(json!({"type":"function_call","call_id":id,"name":name,"arguments":args}));
                        }
                    }
                }
                Part::Result {
                    id,
                    mut name,
                    output,
                    failed,
                } => {
                    let output_text = plain_output(&output);
                    match to {
                        Anthropic => content.push(json!({"type":"tool_result","tool_use_id":id,"content":output_text,"is_error":failed})),
                        Gemini => {
                            if name.is_empty() {
                                name = names.get(&id).context("cannot determine the Gemini function name: tool result has no matching call")?.clone();
                            }
                            let response = match output {
                                Value::Object(_) => output,
                                _ if failed => json!({"error":output_text}),
                                _ => json!({"output":output_text}),
                            };
                            content.push(json!({"functionResponse":{"id":id,"name":name,"response":response}}));
                        }
                        OpenaiChat | OpenaiResponses => {
                            flush_message(out, &mut content, to, role);
                            out.push(if to == OpenaiChat {
                                json!({"role":"tool","tool_call_id":id,"content":output_text})
                            } else {
                                json!({"type":"function_call_output","call_id":id,"output":output_text})
                            });
                        }
                    }
                }
            }
        }
        if chat_calls.is_empty() {
            flush_message(out, &mut content, to, role);
        } else {
            let content = if content.is_empty() {
                Value::Null
            } else {
                json!(content)
            };
            out.push(json!({"role":role,"content":content,"tool_calls":chat_calls}));
        }
        Ok(())
    }
}

fn flush_message(out: &mut Vec<Value>, content: &mut Vec<Value>, to: Protocol, role: &str) {
    if content.is_empty() {
        return;
    }
    let parts = std::mem::take(content);
    out.push(match to {
        Protocol::Gemini => json!({"role":role,"parts":parts}),
        Protocol::OpenaiResponses => json!({"type":"message","role":role,"content":parts}),
        _ => json!({"role":role,"content":parts}),
    });
}

impl Tool {
    fn read(tool: &Value, schema: &str, fallback: &str) -> Result<Self> {
        Ok(Self {
            name: tool["name"]
                .as_str()
                .filter(|s| !s.is_empty())
                .context("tool is missing a name")?
                .into(),
            description: text(&tool["description"]).into(),
            schema: tool
                .get(schema)
                .or(tool.get(fallback))
                .filter(|v| v.is_object())
                .cloned()
                .unwrap_or_else(|| json!({"type":"object","properties":{}})),
        })
    }

    fn encode(&self, to: Protocol) -> Value {
        let mut tool = json!({"name":self.name,"description":self.description});
        match to {
            Protocol::Anthropic => tool["input_schema"] = self.schema.clone(),
            Protocol::Gemini => tool["parametersJsonSchema"] = self.schema.clone(),
            _ => tool["parameters"] = self.schema.clone(),
        }
        match to {
            Protocol::OpenaiChat => json!({"type":"function","function":tool}),
            Protocol::OpenaiResponses => {
                tool["type"] = json!("function");
                tool["strict"] = json!(false);
                tool
            }
            _ => tool,
        }
    }
}

impl Choice {
    fn encode(&self, to: Protocol, v: &mut Value, parallel: Option<bool>) -> Result<()> {
        use Protocol::*;
        let (mode, allowed) = match self {
            Self::Auto => ("auto", &[][..]),
            Self::None => ("none", &[][..]),
            Self::Required(allowed) => ("required", &allowed[..]),
        };
        if to == Gemini {
            let mode = match mode {
                "none" => "NONE",
                "required" => "ANY",
                _ => "AUTO",
            };
            v["toolConfig"] = json!({"functionCallingConfig":{"mode":mode}});
            if !allowed.is_empty() {
                v["toolConfig"]["functionCallingConfig"]["allowedFunctionNames"] = json!(allowed);
            }
            return Ok(());
        }
        let name = match allowed {
            [] => None,
            [name] => Some(name),
            _ => bail!("this upstream protocol cannot select multiple named functions"),
        };
        v["tool_choice"] = match (to, mode, name) {
            (Anthropic, "required", None) => json!({"type":"any"}),
            (Anthropic, _, Some(name)) => json!({"type":"tool","name":name}),
            (Anthropic, _, _) => json!({"type":mode}),
            (OpenaiChat, _, Some(name)) => json!({"type":"function","function":{"name":name}}),
            (OpenaiResponses, _, Some(name)) => json!({"type":"function","name":name}),
            _ => json!(mode),
        };
        if let Some(parallel) = parallel {
            if to == Anthropic {
                if mode != "none" {
                    v["tool_choice"]["disable_parallel_tool_use"] = json!(!parallel);
                }
            } else {
                v["parallel_tool_calls"] = json!(parallel);
            }
        }
        Ok(())
    }
}
