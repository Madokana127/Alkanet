use anyhow::{bail, Context, Result};
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::fmt::Write;

use super::gemini::Replay;
use super::request::{arguments, array, text};
use super::response::{Finish, Identity, Output};
use super::{error_body, usage, usage_for, CustomTools};
use crate::config::Protocol;
use crate::router::sse::{merge_usage, Frames};
use crate::stats::Usage;

type Key = (u64, u64, bool);

pub(in crate::router) struct Converter {
    frames: Frames,
    source: Source,
    target: Target,
}

impl Converter {
    pub fn new(
        from: Protocol,
        to: Protocol,
        model: &str,
        gemini_sse: bool,
        chat_usage: bool,
        replay: Option<Replay>,
        custom_tools: CustomTools,
    ) -> Self {
        Self {
            frames: Frames::default(),
            source: Source {
                protocol: from,
                finish: None,
                stop_sequence: Value::Null,
                done: false,
                gemini_tool: 0,
                usage: None,
                replay,
            },
            target: Target {
                protocol: to,
                identity: Identity::new(to, model),
                output: Vec::new(),
                keys: BTreeMap::new(),
                sequence: 0,
                started: false,
                gemini_sse,
                chat_usage,
                array_started: false,
                buffered_bytes: 0,
                initial_usage: None,
                custom_tools,
            },
        }
    }

    pub fn feed(&mut self, chunk: &[u8], output: &mut String) -> Result<()> {
        let Self {
            frames,
            source,
            target,
        } = self;
        frames.feed(chunk, |data| source.frame(data, target, output))
    }

    pub fn done(&self) -> bool {
        self.source.done
    }

    pub fn finish(&mut self, out: &mut String) -> Result<()> {
        if !self.done()
            && !(self.source.protocol == Protocol::Gemini && self.source.finish.is_some())
        {
            bail!("upstream SSE ended before its terminal event");
        }
        let has_tools = self
            .target
            .output
            .iter()
            .any(|slot| matches!(slot.part, Output::Call { .. }));
        let finish = Finish::from_wire(
            self.source.protocol,
            self.source.finish.as_deref().unwrap_or_default(),
            has_tools,
        );
        self.target.finish(
            finish,
            &self.source.stop_sequence,
            self.source
                .usage
                .map(|u| usage_for(self.source.protocol, self.target.protocol, u)),
            out,
        )
    }

    pub fn fail(&mut self, out: &mut String) {
        let kind = "api_error";
        let message = "alkanet: upstream stream ended early or returned an unsupported event";
        let error = error_body(
            self.target.protocol,
            axum::http::StatusCode::BAD_GATEWAY,
            kind,
            message,
        );
        match self.target.protocol {
            Protocol::OpenaiResponses => self.target.emit(
                "error",
                json!({"code":kind,"message":message,"param":null}),
                out,
            ),
            Protocol::Anthropic => self.target.emit("error", error, out),
            _ => self.target.emit("", error, out),
        }
        self.target.close_json(out);
    }

    pub fn usage(&self) -> Option<Usage> {
        self.source.usage
    }
}

struct Source {
    protocol: Protocol,
    finish: Option<String>,
    stop_sequence: Value,
    done: bool,
    gemini_tool: u64,
    usage: Option<Usage>,
    replay: Option<Replay>,
}

fn index(v: &Value, key: &str) -> u64 {
    v[key].as_u64().unwrap_or_default()
}

impl Source {
    fn frame(&mut self, data: &str, target: &mut Target, out: &mut String) -> Result<()> {
        if self.done || data.trim().is_empty() {
            return Ok(());
        }
        if data.trim() == "[DONE]" && self.protocol == Protocol::OpenaiChat {
            if self.finish.is_none() {
                bail!("Chat Completions sent [DONE] without a finish_reason");
            }
            self.done = true;
            return Ok(());
        }
        let v: Value = serde_json::from_str(data).context("upstream SSE data is not valid JSON")?;
        if v["error"].is_object() {
            bail!("upstream reported an SSE error");
        }
        merge_usage(&mut self.usage, usage(self.protocol, &v));
        if target.protocol == Protocol::Anthropic && !target.started {
            target.initial_usage = self
                .usage
                .map(|u| usage_for(self.protocol, target.protocol, u));
        }
        match self.protocol {
            Protocol::Anthropic => self.anthropic(&v, target, out),
            Protocol::OpenaiChat => self.chat(&v, target, out),
            Protocol::OpenaiResponses => self.responses(&v, target, out),
            Protocol::Gemini => self.gemini(&v, target, out),
        }
    }

    fn anthropic(&mut self, v: &Value, target: &mut Target, out: &mut String) -> Result<()> {
        let i = index(v, "index");
        let block = &v["content_block"];
        let delta = &v["delta"];
        match text(&v["type"]) {
            "message_start" => target.start(out),
            "message_stop" => {
                if self.finish.is_none() {
                    bail!("Anthropic sent message_stop without a stop_reason");
                }
                self.done = true;
            }
            "message_delta" => {
                if let Some(reason) = delta["stop_reason"].as_str() {
                    self.finish = Some(reason.into());
                    self.stop_sequence = delta["stop_sequence"].clone();
                }
            }
            "content_block_start" => match text(&block["type"]) {
                "text" => target.text((i, 0, false), text(&block["text"]), out)?,
                "tool_use" => {
                    let key = (i, 0, true);
                    target.tool(key, text(&block["id"]), text(&block["name"]), out)?;
                    if block["input"].as_object().is_some_and(|o| !o.is_empty()) {
                        target.args(key, &arguments(&block["input"]), out)?;
                    }
                }
                "thinking" | "redacted_thinking" => {}
                kind => bail!("unsupported Anthropic SSE block: {kind}"),
            },
            "content_block_delta" => match text(&delta["type"]) {
                "text_delta" => target.text((i, 0, false), text(&delta["text"]), out)?,
                "input_json_delta" => {
                    target.args((i, 0, true), text(&delta["partial_json"]), out)?
                }
                _ => {}
            },
            "content_block_stop" => {
                target.close((i, 0, false), out)?;
                target.close((i, 0, true), out)?;
            }
            "error" => bail!("Anthropic reported an SSE error"),
            _ => {}
        }
        Ok(())
    }

    fn chat(&mut self, v: &Value, target: &mut Target, out: &mut String) -> Result<()> {
        if let Some(choice) = array(&v["choices"]).first() {
            let delta = &choice["delta"];
            target.start(out);
            if let Some(s) = delta["content"].as_str().or(delta["refusal"].as_str()) {
                target.text((0, 0, false), s, out)?;
            }
            for entry in array(&delta["tool_calls"]) {
                let key = (index(entry, "index"), 0, true);
                let function = &entry["function"];
                target.tool(key, text(&entry["id"]), text(&function["name"]), out)?;
                target.args(key, text(&function["arguments"]), out)?;
            }
            if let Some(reason) = choice["finish_reason"].as_str() {
                self.finish = Some(reason.into());
            }
        }
        Ok(())
    }

    fn responses(&mut self, v: &Value, target: &mut Target, out: &mut String) -> Result<()> {
        let i = index(v, "output_index");
        let key = (i, index(v, "content_index"), false);
        let tool_key = (i, 0, true);
        let item = &v["item"];
        match text(&v["type"]) {
            "response.created" => target.start(out),
            "response.output_item.added" => match text(&item["type"]) {
                "message" | "reasoning" | "configuration_update" => {}
                "function_call" => {
                    target.tool(tool_key, text(&item["call_id"]), text(&item["name"]), out)?;
                    target.args(tool_key, text(&item["arguments"]), out)?;
                }
                kind => bail!("unsupported Responses SSE output item: {kind}"),
            },
            "response.output_text.delta" | "response.refusal.delta" => {
                target.text(key, text(&v["delta"]), out)?
            }
            "response.output_text.done" | "response.refusal.done" => {
                if !target.keys.contains_key(&key) {
                    target.text(key, v["text"].as_str().unwrap_or(text(&v["refusal"])), out)?;
                }
                target.close(key, out)?;
            }
            "response.function_call_arguments.delta" => {
                target.args(tool_key, text(&v["delta"]), out)?
            }
            "response.output_item.done" if item["type"] == "function_call" => {
                target.tool(tool_key, text(&item["call_id"]), text(&item["name"]), out)?;
                if target.empty_args(tool_key) {
                    target.args(tool_key, text(&item["arguments"]), out)?;
                }
                target.close(tool_key, out)?;
            }
            "response.output_item.done" if item["type"] == "message" => {
                for (j, part) in array(&item["content"]).iter().enumerate() {
                    let part_key = (i, j as u64, false);
                    if !target.keys.contains_key(&part_key) {
                        if let Some(full) = part["text"].as_str().or(part["refusal"].as_str()) {
                            target.text(part_key, full, out)?;
                        }
                    }
                    target.close(part_key, out)?;
                }
            }
            "response.completed" | "response.incomplete" => {
                self.finish = Some(text(&v["response"]["incomplete_details"]["reason"]).into());
                self.done = true;
            }
            "response.failed" | "response.cancelled" | "error" => {
                bail!("Responses stream failed or was cancelled")
            }
            _ => {}
        }
        Ok(())
    }

    fn gemini(&mut self, v: &Value, target: &mut Target, out: &mut String) -> Result<()> {
        if v["promptFeedback"]["blockReason"].is_string() {
            self.finish = Some("SAFETY".into());
        }
        if let Some(candidate) = array(&v["candidates"]).first() {
            for part in array(&candidate["content"]["parts"]) {
                if part["thought"] == true {
                    continue;
                }
                if let Some(s) = part["text"].as_str() {
                    target.text((self.gemini_tool, 0, false), s, out)?;
                } else if let Some(call) = part.get("functionCall") {
                    if call["willContinue"] == true || call.get("partialArgs").is_some() {
                        bail!("Gemini partialArgs is not supported for cross-protocol streaming");
                    }
                    target.close((self.gemini_tool, 0, false), out)?;
                    let key = (self.gemini_tool, 0, true);
                    let id = target.identity.call_id(target.output.len());
                    if let Some(replay) = &self.replay {
                        replay.save(&id, call, part);
                    }
                    target.tool(key, &id, text(&call["name"]), out)?;
                    target.args(key, &arguments(&call["args"]), out)?;
                    target.close(key, out)?;
                    self.gemini_tool += 1;
                } else if part.get("thoughtSignature").is_none() {
                    bail!("unsupported Gemini SSE part");
                }
            }
            if let Some(reason) = candidate["finishReason"]
                .as_str()
                .filter(|s| *s != "FINISH_REASON_UNSPECIFIED")
            {
                self.finish = Some(reason.into());
            }
        }
        Ok(())
    }
}

struct Slot {
    part: Output,
    tool_index: usize,
    closed: bool,
}

struct Target {
    protocol: Protocol,
    identity: Identity,
    output: Vec<Slot>,
    keys: BTreeMap<Key, usize>,
    sequence: u32,
    started: bool,
    gemini_sse: bool,
    chat_usage: bool,
    array_started: bool,
    buffered_bytes: usize,
    initial_usage: Option<Value>,
    custom_tools: CustomTools,
}

impl Target {
    fn emit(&mut self, event: &str, mut data: Value, out: &mut String) {
        if self.protocol == Protocol::Gemini && !self.gemini_sse {
            out.push(if self.array_started { ',' } else { '[' });
            self.array_started = true;
            write!(out, "{data}").unwrap();
            return;
        }
        if self.protocol == Protocol::OpenaiResponses {
            data["type"] = json!(event);
            data["sequence_number"] = json!(self.sequence);
            self.sequence += 1;
        }
        if !event.is_empty() {
            writeln!(out, "event: {event}").unwrap();
        }
        write!(out, "data: {data}\n\n").unwrap();
    }

    fn start(&mut self, out: &mut String) {
        if self.started {
            return;
        }
        self.started = true;
        let id = &self.identity;
        match self.protocol {
            Protocol::Anthropic => {
                let usage = self
                    .initial_usage
                    .take()
                    .unwrap_or_else(|| json!({"input_tokens":0,"output_tokens":0}));
                self.emit(
                    "message_start",
                    json!({"type":"message_start","message":{
                "type":"message","id":id.id,"role":"assistant","model":id.model,"content":[],
                "stop_reason":null,"stop_sequence":null,"usage":usage}}),
                    out,
                );
            }
            Protocol::OpenaiChat => {
                self.chat_chunk(json!({"role":"assistant","content":""}), Value::Null, out)
            }
            Protocol::OpenaiResponses => {
                let response = id.responses("in_progress", &[], Value::Null, Finish::Stop);
                self.emit("response.created", json!({"response":response}), out);
                self.emit("response.in_progress", json!({"response":response}), out);
            }
            Protocol::Gemini => {}
        }
    }

    fn chat_chunk(&mut self, delta: Value, finish: Value, out: &mut String) {
        let choices = json!([{"index":0,"delta":delta,"finish_reason":finish}]);
        self.emit("", self.chat_envelope(choices, Value::Null), out);
    }

    fn chat_envelope(&self, choices: Value, usage: Value) -> Value {
        let mut v = json!({"id":self.identity.id,"object":"chat.completion.chunk","created":self.identity.created,
            "model":self.identity.model,"choices":choices});
        if self.chat_usage {
            v["usage"] = usage;
        }
        v
    }

    fn gemini_part(&mut self, part: Value, out: &mut String) {
        self.emit(
            "",
            json!({"responseId":self.identity.id,"modelVersion":self.identity.model,
            "candidates":[{"index":0,"content":{"role":"model","parts":[part]}}]}),
            out,
        );
    }

    fn add(&mut self, key: Key, part: Output, out: &mut String) -> Result<usize> {
        if let Some(&i) = self.keys.get(&key) {
            if self.output[i].closed {
                bail!("upstream SSE reused a closed output block");
            }
            return Ok(i);
        }
        if self.output.len() >= 4096 {
            bail!("upstream SSE has too many output blocks");
        }
        self.start(out);
        let i = self.output.len();
        let call = matches!(part, Output::Call { .. });
        let tool_index = self
            .output
            .iter()
            .filter(|slot| matches!(slot.part, Output::Call { .. }))
            .count();
        match self.protocol {
            Protocol::Anthropic => self.emit(
                "content_block_start",
                json!({"type":"content_block_start","index":i,"content_block":part.anthro()?}),
                out,
            ),
            Protocol::OpenaiResponses => {
                let mut item =
                    part.responses(&self.identity, i, "in_progress", &self.custom_tools)?;
                if !call {
                    item["content"] = json!([]);
                }
                self.emit(
                    "response.output_item.added",
                    json!({"output_index":i,"item":item}),
                    out,
                );
                if !call {
                    self.responses_text_event("response.content_part.added", i, json!({"part":{"type":"output_text","text":"","annotations":[],"logprobs":[]}}), out);
                }
            }
            Protocol::OpenaiChat => {
                if let Output::Call { id, name, .. } = &part {
                    self.chat_chunk(json!({"tool_calls":[{"index":tool_index,"id":id,"type":"function","function":{"name":name,"arguments":""}}]}), Value::Null, out);
                }
            }
            Protocol::Gemini => {}
        }
        self.keys.insert(key, i);
        self.output.push(Slot {
            part,
            tool_index,
            closed: false,
        });
        Ok(i)
    }

    fn responses_text_event(&mut self, event: &str, i: usize, mut fields: Value, out: &mut String) {
        fields["item_id"] = json!(self.identity.item_id(false, i));
        fields["output_index"] = json!(i);
        fields["content_index"] = json!(0);
        self.emit(event, fields, out);
    }

    fn text(&mut self, key: Key, fragment: &str, out: &mut String) -> Result<()> {
        let i = self.add(key, Output::Text(String::new()), out)?;
        let Output::Text(full) = &mut self.output[i].part else {
            bail!("upstream SSE changed the output block type");
        };
        append(full, fragment, &mut self.buffered_bytes)?;
        if fragment.is_empty() {
            return Ok(());
        }
        match self.protocol {
            Protocol::Anthropic => self.emit("content_block_delta", json!({"type":"content_block_delta","index":i,"delta":{"type":"text_delta","text":fragment}}), out),
            Protocol::OpenaiChat => self.chat_chunk(json!({"content":fragment}), Value::Null, out),
            Protocol::OpenaiResponses => self.responses_text_event("response.output_text.delta", i, json!({"delta":fragment,"logprobs":[]}), out),
            Protocol::Gemini => self.gemini_part(json!({"text":fragment}), out),
        }
        Ok(())
    }

    fn tool(&mut self, key: Key, id: &str, name: &str, out: &mut String) -> Result<()> {
        if !self.keys.contains_key(&key) {
            if name.is_empty() {
                bail!("upstream SSE tool call is missing a function name");
            }
            let id = if id.is_empty() {
                self.identity.call_id(self.output.len())
            } else {
                id.into()
            };
            self.add(
                key,
                Output::Call {
                    id,
                    name: name.into(),
                    args: "{}".into(),
                },
                out,
            )?;
            if let Output::Call { args, .. } = &mut self.output[*self.keys.get(&key).unwrap()].part
            {
                args.clear();
            }
        }
        Ok(())
    }

    fn empty_args(&self, key: Key) -> bool {
        self.keys.get(&key).is_some_and(
            |&i| matches!(&self.output[i].part, Output::Call { args, .. } if args.is_empty()),
        )
    }

    fn args(&mut self, key: Key, fragment: &str, out: &mut String) -> Result<()> {
        let i = *self
            .keys
            .get(&key)
            .context("upstream SSE tool arguments have no matching call")?;
        let slot = &mut self.output[i];
        let Output::Call { args, name, .. } = &mut slot.part else {
            bail!("upstream SSE changed the output block type");
        };
        if slot.closed {
            bail!("upstream sent arguments for a closed tool call");
        }
        if fragment.is_empty() {
            return Ok(());
        }
        append(args, fragment, &mut self.buffered_bytes)?;
        let tool_index = slot.tool_index;
        match self.protocol {
            Protocol::Anthropic => self.emit("content_block_delta", json!({"type":"content_block_delta","index":i,"delta":{"type":"input_json_delta","partial_json":fragment}}), out),
            Protocol::OpenaiChat => self.chat_chunk(json!({"tool_calls":[{"index":tool_index,"function":{"arguments":fragment}}]}), Value::Null, out),
            Protocol::OpenaiResponses if !self.custom_tools.contains(name) => self.emit("response.function_call_arguments.delta", json!({"output_index":i,"item_id":self.identity.item_id(true, i),"delta":fragment}), out),
            _ => {}
        }
        Ok(())
    }

    fn close(&mut self, key: Key, out: &mut String) -> Result<()> {
        if let Some(&i) = self.keys.get(&key) {
            self.close_index(i, out)?;
        }
        Ok(())
    }

    fn close_index(&mut self, i: usize, out: &mut String) -> Result<()> {
        if self.output[i].closed {
            return Ok(());
        }
        match self.protocol {
            Protocol::Anthropic => self.emit(
                "content_block_stop",
                json!({"type":"content_block_stop","index":i}),
                out,
            ),
            Protocol::OpenaiResponses => {
                let slot = &self.output[i];
                let item =
                    slot.part
                        .responses(&self.identity, i, "completed", &self.custom_tools)?;
                match &slot.part {
                    Output::Text(s) => {
                        self.responses_text_event(
                            "response.output_text.done",
                            i,
                            json!({"text":s,"logprobs":[]}),
                            out,
                        );
                        self.responses_text_event(
                            "response.content_part.done",
                            i,
                            json!({"part":item["content"][0]}),
                            out,
                        );
                    }
                    Output::Call { .. } if item["type"] == "custom_tool_call" => {
                        self.emit(
                            "response.custom_tool_call_input.delta",
                            json!({"item_id":item["id"],"output_index":i,"delta":item["input"]}),
                            out,
                        );
                        self.emit(
                            "response.custom_tool_call_input.done",
                            json!({"item_id":item["id"],"output_index":i,"input":item["input"]}),
                            out,
                        );
                    }
                    Output::Call { .. } => {
                        self.emit("response.function_call_arguments.done", json!({"item_id":item["id"],"output_index":i,"arguments":item["arguments"],"name":item["name"]}), out);
                    }
                }
                self.emit(
                    "response.output_item.done",
                    json!({"output_index":i,"item":item}),
                    out,
                );
            }
            Protocol::Gemini => {
                if let Output::Call { args, .. } = &mut self.output[i].part {
                    if args.is_empty() {
                        args.push_str("{}");
                    }
                    self.gemini_part(self.output[i].part.gemini()?, out);
                }
            }
            Protocol::OpenaiChat => {
                if let Output::Call { args, .. } = &self.output[i].part {
                    if args.is_empty() {
                        let tool_index = self.output[i].tool_index;
                        self.chat_chunk(json!({"tool_calls":[{"index":tool_index,"function":{"arguments":"{}"}}]}), Value::Null, out);
                    }
                }
            }
        }
        self.output[i].closed = true;
        Ok(())
    }

    fn finish(
        &mut self,
        finish: Finish,
        stop_sequence: &Value,
        usage: Option<Value>,
        out: &mut String,
    ) -> Result<()> {
        self.start(out);
        for i in 0..self.output.len() {
            self.close_index(i, out)?;
        }
        let reason = finish.wire(self.protocol);
        match self.protocol {
            Protocol::Anthropic => {
                let usage = usage.unwrap_or_else(|| json!({"output_tokens":0}));
                self.emit("message_delta", json!({"type":"message_delta","delta":{"stop_reason":reason,"stop_sequence":stop_sequence},"usage":usage}), out);
                self.emit("message_stop", json!({"type":"message_stop"}), out);
            }
            Protocol::OpenaiChat => {
                self.chat_chunk(json!({}), json!(reason), out);
                if self.chat_usage {
                    if let Some(usage) = usage {
                        self.emit("", self.chat_envelope(json!([]), usage), out);
                    }
                }
                out.push_str("data: [DONE]\n\n");
            }
            Protocol::OpenaiResponses => {
                let status = if finish.incomplete() {
                    "incomplete"
                } else {
                    "completed"
                };
                let output = self
                    .output
                    .iter()
                    .enumerate()
                    .map(|(i, slot)| {
                        let call = matches!(slot.part, Output::Call { .. });
                        slot.part.responses(
                            &self.identity,
                            i,
                            if call { "completed" } else { status },
                            &self.custom_tools,
                        )
                    })
                    .collect::<Result<Vec<_>>>()?;
                let response =
                    self.identity
                        .responses(status, &output, usage.unwrap_or(Value::Null), finish);
                self.emit(
                    if finish.incomplete() {
                        "response.incomplete"
                    } else {
                        "response.completed"
                    },
                    json!({"response":response}),
                    out,
                );
            }
            Protocol::Gemini => {
                let mut final_chunk = json!({"responseId":self.identity.id,"modelVersion":self.identity.model,
                    "candidates":[{"index":0,"finishReason":reason}]});
                if let Some(usage) = usage {
                    final_chunk["usageMetadata"] = usage;
                }
                self.emit("", final_chunk, out);
                self.close_json(out);
            }
        }
        Ok(())
    }

    fn close_json(&self, out: &mut String) {
        if self.array_started {
            out.push(']');
        }
    }
}

fn append(full: &mut String, fragment: &str, buffered_bytes: &mut usize) -> Result<()> {
    if full.len() + fragment.len() > 2 * 1024 * 1024 {
        bail!("upstream SSE output block exceeds 2 MiB");
    }
    if *buffered_bytes + fragment.len() > 16 * 1024 * 1024 {
        bail!("upstream SSE conversion buffer exceeds 16 MiB");
    }
    *buffered_bytes += fragment.len();
    full.push_str(fragment);
    Ok(())
}
