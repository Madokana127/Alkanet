use anyhow::{bail, Result};
use serde_json::Value;

use crate::config::Protocol;
use crate::stats::Usage;

#[derive(Default)]
pub(super) struct Frames {
    buf: Vec<u8>,
    data: String,
}

impl Frames {
    pub fn feed(
        &mut self,
        chunk: &[u8],
        mut on_frame: impl FnMut(&str) -> Result<()>,
    ) -> Result<()> {
        const LIMIT: usize = 1 << 20;
        for line in chunk.split_inclusive(|&byte| byte == b'\n') {
            if self.buf.len() + self.data.len() + line.len() > LIMIT {
                self.buf.clear();
                self.data.clear();
                bail!("SSE event exceeds 1 MiB");
            }
            self.buf.extend_from_slice(line);
            if !line.ends_with(b"\n") {
                continue;
            }
            let line = self.buf.strip_suffix(b"\n").unwrap();
            let line = line.strip_suffix(b"\r").unwrap_or(line);
            if line.is_empty() && !self.data.is_empty() {
                self.data.pop();
                on_frame(&std::mem::take(&mut self.data))?;
            } else if let Some(data) = line.strip_prefix(b"data:") {
                let data = data.strip_prefix(b" ").unwrap_or(data);
                self.data.push_str(std::str::from_utf8(data)?);
                self.data.push('\n');
            }
            self.buf.clear();
        }
        Ok(())
    }
}

pub(super) fn merge_usage(total: &mut Option<Usage>, next: Option<Usage>) {
    if let Some(next) = next {
        let total = total.get_or_insert_with(Usage::default);
        total.input = total.input.max(next.input);
        total.output = total.output.max(next.output);
        total.cache_read = total.cache_read.max(next.cache_read);
        total.cache_create = total.cache_create.max(next.cache_create);
    }
}

#[derive(Default)]
pub(super) struct Parser {
    frames: Frames,
    usage: Option<Usage>,
}

impl Parser {
    pub fn feed(&mut self, chunk: &[u8], protocol: Protocol) {
        let usage = &mut self.usage;
        if self
            .frames
            .feed(chunk, |payload| {
                if let Ok(event) = serde_json::from_str::<Value>(payload) {
                    merge_usage(usage, super::wire::usage(protocol, &event));
                }
                Ok(())
            })
            .is_err()
        {
            self.frames = Frames::default();
        }
    }

    pub fn usage(&self) -> Option<Usage> {
        self.usage
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_usage_across_arbitrary_chunks() {
        let stream = concat!(
            "event: message_start\n",
            "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12,\"cache_read_input_tokens\":3}}}\n\n",
            "event: content_block_delta\n",
            "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"hi\"}}\n\n",
            "event: message_delta\n",
            "data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n",
        );
        let mut parser = Parser::default();
        for byte in stream.as_bytes() {
            parser.feed(&[*byte], Protocol::Anthropic);
        }
        let usage = parser.usage().expect("应解析出 usage");
        assert_eq!(usage.input, 12);
        assert_eq!(usage.output, 9);
        assert_eq!(usage.cache_read, 3);
    }

    #[test]
    fn handles_crlf_and_ignores_garbage() {
        let mut parser = Parser::default();
        parser.feed(b"data: not-json\r\n\r\n", Protocol::Anthropic);
        parser.feed(
            b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\r\n\r\n",
            Protocol::Anthropic,
        );
        assert_eq!(parser.usage().unwrap().output, 5);
    }

    #[test]
    fn keeps_max_value() {
        let mut parser = Parser::default();
        parser.feed(
            b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\n\n",
            Protocol::Anthropic,
        );
        parser.feed(
            b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n",
            Protocol::Anthropic,
        );
        parser.feed(
            b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\n",
            Protocol::Anthropic,
        );
        assert_eq!(parser.usage().unwrap().output, 9);
    }
}
