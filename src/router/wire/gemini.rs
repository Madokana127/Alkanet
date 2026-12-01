use serde_json::{json, Value};
use std::collections::VecDeque;
use std::sync::{Arc, Mutex};

#[derive(Clone, Default)]
pub(in crate::router) struct History(Arc<Mutex<VecDeque<Call>>>);

struct Call {
    scope: Arc<Scope>,
    public_id: String,
    upstream_id: Option<String>,
    signature: Option<String>,
}

#[derive(PartialEq, Eq)]
struct Scope {
    agent: String,
    provider: String,
    model: String,
}

pub(in crate::router) struct Replay {
    scope: Arc<Scope>,
    history: History,
}

impl History {
    pub fn scoped(&self, agent: &str, provider: &str, model: &str) -> Replay {
        Replay {
            scope: Arc::new(Scope {
                agent: agent.into(),
                provider: provider.into(),
                model: model.into(),
            }),
            history: self.clone(),
        }
    }
}

impl Replay {
    pub fn save(&self, public_id: &str, upstream: &Value, part: &Value) {
        let mut history = self.history.0.lock().unwrap_or_else(|err| err.into_inner());
        if history.len() >= 256 {
            history.pop_front();
        }
        history.push_back(Call {
            scope: self.scope.clone(),
            public_id: public_id.into(),
            upstream_id: upstream["id"]
                .as_str()
                .filter(|s| !s.is_empty() && s.len() <= 1024)
                .map(str::to_owned),
            signature: part["thoughtSignature"]
                .as_str()
                .filter(|s| s.len() <= 128 * 1024)
                .map(str::to_owned),
        });
    }

    pub fn apply(&self, request: &mut Value) {
        let generation = if request.get("generateContentRequest").is_some() {
            &mut request["generateContentRequest"]
        } else {
            request
        };
        let Some(contents) = generation["contents"].as_array_mut() else {
            return;
        };
        let history = self.history.0.lock().unwrap_or_else(|err| err.into_inner());
        let modern_model = self
            .scope
            .model
            .trim_start_matches("models/")
            .strip_prefix("gemini-")
            .and_then(|s| s.split(['.', '-']).next())
            .and_then(|s| s.parse::<u32>().ok())
            .is_some_and(|version| version >= 3);
        for turn in contents {
            let Some(parts) = turn["parts"].as_array_mut() else {
                continue;
            };
            let mut first_call = true;
            for part in parts {
                let field = if part.get("functionCall").is_some() {
                    "functionCall"
                } else if part.get("functionResponse").is_some() {
                    "functionResponse"
                } else {
                    continue;
                };
                let id = part[field]["id"].as_str().unwrap_or_default();
                let found = history
                    .iter()
                    .rev()
                    .find(|call| call.public_id == id && call.scope == self.scope);
                if let Some(call) = found {
                    let block = part[field].as_object_mut().unwrap();
                    match &call.upstream_id {
                        Some(id) => {
                            block.insert("id".into(), json!(id));
                        }
                        None => {
                            block.remove("id");
                        }
                    }
                }
                if field == "functionCall" {
                    if let Some(signature) = found.and_then(|call| call.signature.as_ref()) {
                        part["thoughtSignature"] = json!(signature);
                    } else if first_call && modern_model {
                        // Gemini 的跨模型历史标记；实际收到的签名优先按原样重放。
                        part["thoughtSignature"] = json!("context_engineering_is_the_way_to_go");
                    }
                    first_call = false;
                }
            }
        }
    }
}
