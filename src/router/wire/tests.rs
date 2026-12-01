use axum::body::{to_bytes, Body};
use axum::extract::Request;
use axum::http::{header, StatusCode};
use axum::response::{IntoResponse, Json, Response};
use axum::Router;
use bytes::Bytes;
use serde_json::{json, Value};
use tokio::net::TcpListener;

use super::{Endpoint, Operation};
use crate::config::Protocol::{self, *};
use crate::paths::Paths;
use crate::router::{health, proxy, AppState, ConfigCache};

const WIRES: [(Protocol, &str); 4] = [
    (Anthropic, "anthropic"),
    (OpenaiChat, "openai_chat"),
    (OpenaiResponses, "openai_responses"),
    (Gemini, "gemini"),
];

fn request(wire: Protocol, stream: bool) -> (String, Value) {
    let alias = "alkanet-main";
    let (path, mut body) = match wire {
        Anthropic => (
            "/v1/messages",
            json!({
                "model":alias,"max_tokens":64,"system":"follow the system",
                "messages":[{"role":"user","content":"user text"},
                    {"role":"assistant","content":[{"type":"tool_use","id":"previous_call","name":"read_number","input":{"x":7}}]},
                    {"role":"user","content":[{"type":"tool_result","tool_use_id":"previous_call","content":"tool result text"}]}],
                "tools":[{"name":"read_number","input_schema":{"type":"object"}}]
            }),
        ),
        OpenaiChat => (
            "/v1/chat/completions",
            json!({
                "model":alias,"max_completion_tokens":64,
                "messages":[{"role":"system","content":"follow the system"},{"role":"user","content":"user text"},
                    {"role":"assistant","tool_calls":[{"id":"previous_call","type":"function","function":{"name":"read_number","arguments":"{\"x\":7}"}}]},
                    {"role":"tool","tool_call_id":"previous_call","content":"tool result text"}],
                "tools":[{"type":"function","function":{"name":"read_number","parameters":{"type":"object"}}}],
                "stream_options":{"include_usage":true}
            }),
        ),
        OpenaiResponses => (
            "/v1/responses",
            json!({
                "model":alias,"max_output_tokens":64,"instructions":"follow the system",
                "input":[{"role":"user","content":"user text"},
                    {"type":"function_call","call_id":"previous_call","name":"read_number","arguments":"{\"x\":7}"},
                    {"type":"function_call_output","call_id":"previous_call","output":"tool result text"}],
                "tools":[{"type":"function","name":"read_number","parameters":{"type":"object"}}]
            }),
        ),
        Gemini => (
            if stream {
                "/v1beta/models/alkanet-main:streamGenerateContent?alt=sse&key=test-token"
            } else {
                "/v1beta/models/alkanet-main:generateContent?key=test-token"
            },
            json!({
                "systemInstruction":{"parts":[{"text":"follow the system"}]},
                "contents":[{"role":"user","parts":[{"text":"user text"}]},
                    {"role":"model","parts":[{"functionCall":{"id":"previous_call","name":"read_number","args":{"x":7}}}]},
                    {"role":"user","parts":[{"functionResponse":{"id":"previous_call","name":"read_number","response":{"output":"tool result text"}}}]}],
                "tools":[{"functionDeclarations":[{"name":"read_number","parametersJsonSchema":{"type":"object"}}]}],
                "generationConfig":{"maxOutputTokens":64}
            }),
        ),
    };
    if wire != Gemini {
        body["stream"] = json!(stream);
    }
    body["nativeOnlyField"] = json!(true);
    (path.into(), body)
}

fn reply(wire: Protocol) -> Value {
    match wire {
        Anthropic => json!({"model":"upstream-anthropic","type":"message","stop_reason":"tool_use",
            "content":[{"type":"text","text":"visible text"},{"type":"tool_use","id":"call_demo","name":"read_number","input":{"x":8}}],
            "usage":{"input_tokens":9,"output_tokens":3},"nativeOnlyField":true}),
        OpenaiChat => {
            json!({"model":"upstream-openai_chat","choices":[{"finish_reason":"tool_calls","message":{
            "role":"assistant","content":"visible text","tool_calls":[{"id":"call_demo","type":"function","function":{"name":"read_number","arguments":"{\"x\":8}"}}]}}],
            "usage":{"prompt_tokens":9,"completion_tokens":3},"nativeOnlyField":true})
        }
        OpenaiResponses => {
            json!({"model":"upstream-openai_responses","status":"completed","output":[
            {"type":"message","content":[{"type":"output_text","text":"visible text"}]},
            {"type":"function_call","call_id":"call_demo","name":"read_number","arguments":"{\"x\":8}"}],
            "usage":{"input_tokens":9,"output_tokens":3},"nativeOnlyField":true})
        }
        Gemini => {
            json!({"modelVersion":"upstream-gemini","candidates":[{"content":{"role":"model","parts":[
            {"text":"visible text"},{"functionCall":{"id":"call_demo","name":"read_number","args":{"x":8}}}]},"finishReason":"STOP"}],
            "usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":3},"nativeOnlyField":true})
        }
    }
}

fn sse(wire: Protocol) -> String {
    let events = match wire {
        Anthropic => vec![
            json!({"type":"message_start","message":{"usage":{"input_tokens":9}}}),
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}),
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"visible text"}}),
            json!({"type":"content_block_stop","index":0}),
            json!({"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_demo","name":"read_number","input":{}}}),
            json!({"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}),
            json!({"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"8}"}}),
            json!({"type":"content_block_stop","index":1}),
            json!({"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}),
            json!({"type":"message_stop"}),
        ],
        OpenaiChat => vec![
            json!({"choices":[{"delta":{"content":"visible text"}}]}),
            json!({"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_demo","function":{"name":"read_number","arguments":"{\"x\":"}}]}}]}),
            json!({"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"8}"}}]},"finish_reason":"tool_calls"}]}),
            json!({"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":3}}),
        ],
        OpenaiResponses => vec![
            json!({"type":"response.created","response":{"status":"in_progress"}}),
            json!({"type":"response.output_item.added","output_index":2,"item":{"type":"configuration_update"}}),
            json!({"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"visible text"}),
            json!({"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"call_demo","name":"read_number","arguments":""}}),
            json!({"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"x\":"}),
            json!({"type":"response.function_call_arguments.delta","output_index":1,"delta":"8}"}),
            json!({"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"call_demo","name":"read_number","arguments":"{\"x\":8}"}}),
            json!({"type":"response.completed","response":reply(wire)}),
        ],
        Gemini => vec![reply(wire)],
    };
    let mut output = String::from(": raw passthrough marker\r\n\r\n");
    for event in events {
        output.push_str(&format!("data: {event}\r\n\r\n"));
    }
    if wire == OpenaiChat {
        output.push_str("data: [DONE]\r\n\r\n");
    }
    output
}

async fn mock(request: Request) -> Response {
    let (parts, body) = request.into_parts();
    let path = parts.uri.path();
    if path == "/v1/messages/count_tokens" {
        return Json(json!({"input_tokens":41})).into_response();
    }
    let detected = Endpoint::from_path(path);
    let wire = if path == "/custom-chat" {
        OpenaiChat
    } else {
        detected.as_ref().unwrap().protocol
    };
    let name = WIRES
        .iter()
        .find(|(protocol, _)| *protocol == wire)
        .unwrap()
        .1;
    let request_body = to_bytes(body, 64 * 1024).await.unwrap();
    let body: Value = serde_json::from_slice(&request_body).unwrap();
    let model = format!("upstream-{name}");
    if wire == Gemini {
        assert!(path.contains(&model), "{path}");
    } else {
        assert_eq!(body["model"], model);
    }
    assert_eq!(
        parts.headers.get("authorization").unwrap(),
        "Bearer upstream-test-key"
    );
    assert!(!parts.headers.contains_key("x-goog-api-key"));
    assert!(!parts.uri.query().unwrap_or("").contains("test-token"));
    for common in [
        "follow the system",
        "user text",
        "previous_call",
        "read_number",
        "tool result text",
    ] {
        assert!(
            body.to_string().contains(common),
            "{name} missing {common}: {body}"
        );
    }
    assert_eq!(
        body["nativeOnlyField"] == true,
        parts.headers.contains_key("x-native-only")
    );
    let stream = body["stream"] == true
        || detected.is_some_and(|e| e.operation == Operation::StreamGenerate);
    if stream {
        let pieces = sse(wire)
            .as_bytes()
            .chunks(53)
            .map(|p| Ok::<_, std::io::Error>(Bytes::copy_from_slice(p)))
            .collect::<Vec<_>>();
        (
            [(header::CONTENT_TYPE, "text/event-stream")],
            Body::from_stream(futures_util::stream::iter(pieces)),
        )
            .into_response()
    } else {
        Json(reply(wire)).into_response()
    }
}

#[tokio::test]
async fn gateway_matrix_covers_16_pairs_stream_and_json() {
    let home = std::env::temp_dir().join(format!(
        "alkanet-wire-matrix-{}-{}",
        std::process::id(),
        chrono::Utc::now().timestamp_micros()
    ));
    let paths = Paths::new(home.clone(), home.join("claude.json"));
    paths.ensure().unwrap();
    let upstream = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let origin = format!("http://{}", upstream.local_addr().unwrap());
    let mock_task = tokio::spawn(async move {
        axum::serve(upstream, Router::new().fallback(mock))
            .await
            .unwrap();
    });
    let mut config = "default = \"main\"\n[retry]\nattempts = 1\n[routes.main]\nprovider = \"anthropic\"\nmodel = \"upstream-anthropic\"\n".to_string();
    for (wire, name) in WIRES {
        config.push_str(&format!("\n[agents.{name}]\ndefault = \"main\"\n[agents.{name}.routes.main]\nprovider = \"{name}\"\nmodel = \"upstream-{name}\"\n[providers.{name}]\nbase_url = \"{origin}\"\nprotocol = \"{name}\"\nkey_env = \"MOCK_KEY\"\nauth = \"bearer\"\n"));
        if wire == OpenaiChat {
            config.push_str(&format!("endpoint = \"{origin}/custom-chat\"\n"));
        }
    }
    std::fs::write(&paths.config, config).unwrap();
    crate::keystore::Vault::new(&paths)
        .update_with(|keys| {
            keys.insert("MOCK_KEYS".into(), "upstream-test-key".into());
            Ok(())
        })
        .unwrap();
    let snapshot = ConfigCache::load(&paths).unwrap();
    let client = crate::http::upstream(Some(std::time::Duration::from_secs(8)), None).unwrap();
    let router_state = AppState::new(paths.clone(), client.clone(), snapshot, "test-token".into());
    let gateway = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", gateway.local_addr().unwrap());
    let gateway_task = tokio::spawn(async move {
        let app = Router::new()
            .route("/alkanet/health", axum::routing::get(health))
            .fallback(proxy)
            .with_state(router_state);
        axum::serve(gateway, app).await.unwrap();
    });
    for (from, _) in WIRES {
        for (to, profile) in WIRES {
            for stream in [false, true] {
                let context = format!("{from:?} → {to:?}, stream={stream}");
                let (path, body) = request(from, stream);
                let mut req = client
                    .post(format!("{base}/agents/{profile}{path}"))
                    .json(&body);
                if from != Gemini {
                    req = req.bearer_auth("test-token");
                }
                if from == to {
                    req = req.header("x-native-only", "keep");
                }
                let response = req.send().await.unwrap();
                let status = response.status();
                let text = response.text().await.unwrap();
                assert_eq!(status, StatusCode::OK, "{context}: {text}");
                assert!(
                    text.contains("visible text") && text.contains("read_number"),
                    "{context}: {text}"
                );
                let expected_id = if to == Gemini && from != to {
                    "call_"
                } else {
                    "call_demo"
                };
                assert!(
                    text.contains(expected_id),
                    "{context}: tool ID missing: {text}"
                );
                if from == to {
                    assert_eq!(
                        text,
                        if stream {
                            sse(to)
                        } else {
                            reply(to).to_string()
                        },
                        "{context}: same protocol should preserve response bytes"
                    );
                } else if stream {
                    let end = match from {
                        Anthropic => "message_stop",
                        OpenaiChat => "[DONE]",
                        OpenaiResponses => "response.completed",
                        Gemini => "finishReason",
                    };
                    assert!(
                        text.contains(end) && !text.contains("raw passthrough marker"),
                        "{context}: {text}"
                    );
                    assert!(
                        text.contains("usage") || text.contains("usageMetadata"),
                        "{context}: usage missing"
                    );
                } else {
                    let v: Value = serde_json::from_str(&text).unwrap();
                    let usage = super::usage(from, &v).expect("converted usage");
                    assert_eq!((usage.input, usage.output), (9, 3), "{context}");
                    let model = v.get(if from == Gemini {
                        "modelVersion"
                    } else {
                        "model"
                    });
                    assert_eq!(
                        model.and_then(Value::as_str),
                        Some("alkanet-main"),
                        "{context}"
                    );
                }
            }
        }
    }
    let count: Value = client
        .post(format!("{base}/agents/anthropic/v1/responses/input_tokens"))
        .bearer_auth("test-token")
        .json(&json!({"model":"alkanet-main","input":"a"}))
        .send()
        .await
        .unwrap()
        .json()
        .await
        .unwrap();
    assert_eq!(count["input_tokens"], 41);
    let health: Value = client
        .get(format!("{base}/alkanet/health"))
        .send()
        .await
        .unwrap()
        .json()
        .await
        .unwrap();
    assert_eq!(
        health["agent_activity"]["anthropic"]["protocol"],
        "openai_responses"
    );
    let unknown = client
        .post(format!("{base}/agents/unknown/v1/messages"))
        .bearer_auth("test-token")
        .json(&json!({"model":"alkanet-main"}))
        .send()
        .await
        .unwrap();
    assert_eq!(unknown.status(), StatusCode::NOT_FOUND);
    gateway_task.abort();
    mock_task.abort();
    let _ = std::fs::remove_dir_all(home);
}

#[test]
fn incomplete_stream_emits_an_error_without_success() {
    let mut converter = super::stream::Converter::new(
        OpenaiChat,
        OpenaiResponses,
        "client-model",
        true,
        false,
        None,
        super::CustomTools::default(),
    );
    let mut out = String::new();
    converter
        .feed(
            b"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n",
            &mut out,
        )
        .unwrap();
    assert!(out.contains("response.output_text.delta"));
    assert!(converter.finish(&mut out).is_err());
    converter.fail(&mut out);
    assert!(out.contains("event: error"));
    assert!(!out.contains("response.completed"));
}

#[test]
fn gemini_function_result_replays_the_signature_only_for_its_route() {
    let history = super::gemini::History::default();
    let replay = history.scoped("agent1", "google", "gemini-4-test");
    let mut upstream = reply(Gemini);
    upstream["candidates"][0]["content"]["parts"][1]["thoughtSignature"] =
        json!("upstream-signature");
    let reply = super::convert_response(
        Gemini,
        Anthropic,
        &upstream,
        "alkanet-main",
        Some(&replay),
        &super::CustomTools::default(),
    )
    .unwrap();
    let call = &reply["content"][1];
    assert_ne!(call["id"], "call_demo");
    let request = json!({"messages":[
        {"role":"user","content":"call a tool"},
        {"role":"assistant","content":[call]},
        {"role":"user","content":[{"type":"tool_result","tool_use_id":call["id"],"content":"tool result"}]}
    ]});
    let translated = super::convert_request(
        Anthropic,
        Gemini,
        &request,
        "gemini-4-test",
        Operation::Generate,
        false,
    )
    .unwrap();
    let mut same_route = translated.clone();
    replay.apply(&mut same_route);
    assert_eq!(
        same_route["contents"][1]["parts"][0]["functionCall"]["id"],
        "call_demo"
    );
    assert_eq!(
        same_route["contents"][1]["parts"][0]["thoughtSignature"],
        "upstream-signature"
    );
    assert_eq!(
        same_route["contents"][2]["parts"][0]["functionResponse"]["id"],
        "call_demo"
    );
    let mut another_route = translated;
    history
        .scoped("agent2", "google", "gemini-4-test")
        .apply(&mut another_route);
    assert_eq!(
        another_route["contents"][1]["parts"][0]["functionCall"]["id"],
        call["id"]
    );
    assert_ne!(
        another_route["contents"][1]["parts"][0]["thoughtSignature"],
        "upstream-signature"
    );
}

#[test]
fn responses_custom_tool_preserves_freeform_text_across_function_protocol() {
    let v = json!({
        "input":[{"role":"user","content":"call the tool"},
            {"type":"custom_tool_call","call_id":"call_id","name":"read_title","input":"page\n1"},
            {"type":"custom_tool_call_output","call_id":"call_id","output":"title"}],
        "tools":[{"type":"custom","name":"read_title","description":"Read a title","format":{"type":"text"}}]
    });
    let custom = super::CustomTools::from_request(OpenaiResponses, &v);
    let target_req = super::convert_request(
        OpenaiResponses,
        Anthropic,
        &v,
        "upstream",
        Operation::Generate,
        false,
    )
    .unwrap();
    assert_eq!(
        target_req["tools"][0]["input_schema"]["properties"]["input"]["type"],
        "string"
    );
    assert_eq!(
        target_req["messages"][1]["content"][0]["input"]["input"],
        "page\n1"
    );
    assert_eq!(
        target_req["messages"][2]["content"][0]["tool_use_id"],
        "call_id"
    );

    let upstream = json!({"stop_reason":"tool_use","content":[
        {"type":"tool_use","id":"call_demo","name":"read_title","input":{"input":"page\n2"}}
    ]});
    let converted = super::convert_response(
        Anthropic,
        OpenaiResponses,
        &upstream,
        "client",
        None,
        &custom,
    )
    .unwrap();
    assert_eq!(converted["output"][0]["type"], "custom_tool_call");
    assert_eq!(converted["output"][0]["input"], "page\n2");
    let mut converter = super::stream::Converter::new(
        Anthropic,
        OpenaiResponses,
        "client",
        true,
        false,
        None,
        custom,
    );
    let events = [
        json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_demo","name":"read_title","input":{}}}),
        json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"input\":"}}),
        json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"page\\n2\"}"}}),
        json!({"type":"content_block_stop","index":0}),
        json!({"type":"message_delta","delta":{"stop_reason":"tool_use"}}),
        json!({"type":"message_stop"}),
    ];
    let mut out = String::new();
    for event in events {
        converter
            .feed(format!("data: {event}\n\n").as_bytes(), &mut out)
            .unwrap();
    }
    converter.finish(&mut out).unwrap();
    assert!(
        out.contains("response.custom_tool_call_input.delta") && out.contains("response.completed")
    );
    assert!(out.contains(r#"page\n2"#) && !out.contains("response.function_call_arguments"));
}
