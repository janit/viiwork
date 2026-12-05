package anthropic

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// writer translates what the node writes (OpenAI JSON, an OpenAI SSE stream,
// or an OpenAI-shaped error) into the Messages API's shapes.
//
// A stream is translated as it arrives: text and thinking deltas go out at
// once. Tool calls are held until the engine finishes them and then written
// as whole tool_use blocks, because OpenAI may interleave the arguments of
// parallel calls and a Messages stream can never reopen a block it closed. A
// JSON reply or an error is held whole and written by Finish.
type writer struct {
	w      http.ResponseWriter
	f      http.Flusher
	header http.Header

	status int
	mode   int
	buf    []byte // the held body (modeWhole, modeError) or a partial SSE line (modeStream)
	out    bytes.Buffer

	// stream state
	id         string
	model      string
	started    bool // message_start sent
	open       string
	index      int // the next block's index
	finish     string
	stopped    bool // message_stop sent
	tools      []*pendingTool
	usage      oaUsage
	usageKnown bool
}

const (
	modeUnset = iota
	modeStream
	modeWhole
	modeError
)

type pendingTool struct {
	id, name string
	args     strings.Builder
}

func newWriter(w http.ResponseWriter) *writer {
	f, _ := w.(http.Flusher)
	return &writer{w: w, f: f, header: w.Header()}
}

func (t *writer) Header() http.Header { return t.header }

// Unwrap lets http.ResponseController reach the connection for deadlines.
func (t *writer) Unwrap() http.ResponseWriter { return t.w }

func (t *writer) WriteHeader(status int) {
	if t.mode != modeUnset {
		return
	}
	t.status = status
	t.header.Del("Content-Length") // every mode changes the body's length
	switch {
	case status >= 400:
		t.mode = modeError
	case strings.Contains(t.header.Get("Content-Type"), "text/event-stream"):
		t.mode = modeStream
		t.w.WriteHeader(status)
	default:
		t.mode = modeWhole
	}
}

func (t *writer) Write(p []byte) (int, error) {
	if t.mode == modeUnset {
		t.WriteHeader(http.StatusOK)
	}
	if t.mode != modeStream {
		t.buf = append(t.buf, p...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	for {
		nl := bytes.IndexByte(t.buf, '\n')
		if nl < 0 {
			break
		}
		t.line(bytes.TrimRight(t.buf[:nl], "\r"))
		t.buf = t.buf[nl+1:]
	}
	if t.out.Len() > 0 {
		if _, err := t.w.Write(t.out.Bytes()); err != nil {
			t.out.Reset()
			return 0, err
		}
		t.out.Reset()
	}
	return len(p), nil
}

func (t *writer) Flush() {
	if t.mode == modeStream && t.f != nil {
		t.f.Flush()
	}
}

// Finish writes what was held back. A stream that ended without the engine's
// last event (a backend that died, a peer that went away) gets an error
// event, so the client knows the reply is incomplete rather than short.
func (t *writer) Finish() {
	switch t.mode {
	case modeStream:
		if len(t.buf) > 0 {
			t.line(bytes.TrimRight(t.buf, "\r"))
			t.buf = nil
		}
		if !t.stopped {
			if t.finish != "" {
				t.end()
			} else {
				t.closeBlock()
				t.event("error", errorBody("api_error", "the reply ended before the model finished"))
				t.stopped = true
			}
		}
		if t.out.Len() > 0 {
			t.w.Write(t.out.Bytes())
			t.out.Reset()
		}
		t.Flush()
	case modeWhole:
		body, ok := translateWhole(t.buf)
		if !ok {
			t.writeJSON(http.StatusBadGateway, errorBody("api_error", "the engine's reply could not be read"))
			return
		}
		t.writeJSON(t.status, body)
	case modeError:
		t.writeJSON(t.status, translateError(t.status, t.buf))
	}
}

func (t *writer) writeJSON(status int, v any) {
	b, _ := json.Marshal(v)
	t.header.Set("Content-Type", "application/json")
	t.header.Set("Content-Length", strconv.Itoa(len(b)))
	t.w.WriteHeader(status)
	t.w.Write(b)
}

// OpenAI shapes, as much of them as the translation reads.
type oaUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type oaDeltaToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string            `json:"content"`
			ReasoningContent string            `json:"reasoning_content"`
			Reasoning        string            `json:"reasoning"`
			ToolCalls        []oaDeltaToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func (t *writer) line(l []byte) {
	if t.stopped || !bytes.HasPrefix(l, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(l[len("data:"):])
	if bytes.Equal(payload, []byte("[DONE]")) {
		if t.finish != "" || t.started {
			t.end()
		}
		return
	}
	var c oaChunk
	if json.Unmarshal(payload, &c) != nil {
		return
	}
	if c.Error != nil {
		t.closeBlock()
		t.event("error", errorBody("api_error", c.Error.Message))
		t.stopped = true
		return
	}
	if c.Model != "" && t.model == "" {
		t.model = c.Model
	}
	t.start()
	if c.Usage != nil {
		t.usage, t.usageKnown = *c.Usage, true
	}
	for _, ch := range c.Choices {
		if s := ch.Delta.ReasoningContent + ch.Delta.Reasoning; s != "" {
			t.delta("thinking", "thinking_delta", "thinking", s)
		}
		if ch.Delta.Content != "" {
			t.delta("text", "text_delta", "text", ch.Delta.Content)
		}
		for _, tc := range ch.Delta.ToolCalls {
			for len(t.tools) <= tc.Index {
				t.tools = append(t.tools, &pendingTool{})
			}
			p := t.tools[tc.Index]
			if tc.ID != "" {
				p.id = tc.ID
			}
			if tc.Function.Name != "" {
				p.name = tc.Function.Name
			}
			p.args.WriteString(tc.Function.Arguments)
		}
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			t.finish = *ch.FinishReason
		}
	}
}

func (t *writer) start() {
	if t.started {
		return
	}
	t.started = true
	t.id = newID("msg_")
	t.event("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": t.id, "type": "message", "role": "assistant", "model": t.model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]int64{"input_tokens": 0, "output_tokens": 0},
		},
	})
}

// delta appends to the open block of kind, opening it (and closing any other)
// first.
func (t *writer) delta(kind, deltaType, field, s string) {
	if t.open != kind {
		t.closeBlock()
		cb := map[string]any{"type": kind, field: ""}
		if kind == "thinking" {
			cb["signature"] = ""
		}
		t.event("content_block_start", map[string]any{"type": "content_block_start", "index": t.index, "content_block": cb})
		t.open = kind
	}
	t.event("content_block_delta", map[string]any{
		"type": "content_block_delta", "index": t.index,
		"delta": map[string]string{"type": deltaType, field: s},
	})
}

func (t *writer) closeBlock() {
	if t.open == "" {
		return
	}
	if t.open == "thinking" {
		// The client keeps a thinking block's signature and sends it back;
		// this one only says where the block came from, and Decode drops it.
		t.event("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": t.index,
			"delta": map[string]string{"type": "signature_delta", "signature": "viiwork"},
		})
	}
	t.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": t.index})
	t.open = ""
	t.index++
}

// end writes the held tool calls, the stop reason and usage, and message_stop.
func (t *writer) end() {
	if t.stopped {
		return
	}
	t.start()
	t.closeBlock()
	for _, p := range t.tools {
		if p.name == "" {
			continue
		}
		id := p.id
		if id == "" {
			id = newID("toolu_")
		}
		t.event("content_block_start", map[string]any{
			"type": "content_block_start", "index": t.index,
			"content_block": map[string]any{"type": "tool_use", "id": id, "name": p.name, "input": map[string]any{}},
		})
		t.event("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": t.index,
			"delta": map[string]string{"type": "input_json_delta", "partial_json": toolInput(p.args.String())},
		})
		t.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": t.index})
		t.index++
	}
	reason := stopReason(t.finish, len(t.tools) > 0)
	usage := map[string]int64{}
	if t.usageKnown {
		in, cached := splitPrompt(t.usage)
		usage["input_tokens"] = in
		usage["output_tokens"] = t.usage.CompletionTokens
		if cached > 0 {
			usage["cache_read_input_tokens"] = cached
		}
	} else {
		usage["output_tokens"] = 0
	}
	t.event("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": reason, "stop_sequence": nil},
		"usage": usage,
	})
	t.event("message_stop", map[string]string{"type": "message_stop"})
	t.stopped = true
}

func (t *writer) event(name string, v any) {
	b, _ := json.Marshal(v)
	t.out.WriteString("event: ")
	t.out.WriteString(name)
	t.out.WriteString("\ndata: ")
	t.out.Write(b)
	t.out.WriteString("\n\n")
}

// splitPrompt is the prompt's uncached and cached tokens: Anthropic counts
// input_tokens without the part read from cache.
func splitPrompt(u oaUsage) (in, cached int64) {
	if u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
	}
	in = u.PromptTokens - cached
	if in < 0 {
		in = 0
	}
	return in, cached
}

func stopReason(finish string, tools bool) string {
	switch finish {
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	case "content_filter":
		return "refusal"
	}
	if tools {
		return "tool_use"
	}
	return "end_turn"
}

// toolInput is a call's arguments as a JSON object. An engine that produced
// something else has its text kept under one key rather than lost.
func toolInput(args string) string {
	s := strings.TrimSpace(args)
	if s == "" {
		return "{}"
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &obj) == nil {
		return s
	}
	b, _ := json.Marshal(map[string]string{"input": args})
	return string(b)
}

type oaWhole struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content          *string      `json:"content"`
			ReasoningContent string       `json:"reasoning_content"`
			Reasoning        string       `json:"reasoning"`
			ToolCalls        []oaToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
}

func translateWhole(raw []byte) (map[string]any, bool) {
	var r oaWhole
	if json.Unmarshal(raw, &r) != nil || len(r.Choices) == 0 {
		return nil, false
	}
	ch := r.Choices[0]
	content := []any{}
	if s := ch.Message.ReasoningContent + ch.Message.Reasoning; s != "" {
		content = append(content, map[string]string{"type": "thinking", "thinking": s, "signature": "viiwork"})
	}
	if ch.Message.Content != nil && *ch.Message.Content != "" {
		content = append(content, map[string]string{"type": "text", "text": *ch.Message.Content})
	}
	for _, c := range ch.Message.ToolCalls {
		id := c.ID
		if id == "" {
			id = newID("toolu_")
		}
		content = append(content, map[string]any{
			"type": "tool_use", "id": id, "name": c.Function.Name,
			"input": json.RawMessage(toolInput(c.Function.Arguments)),
		})
	}
	usage := map[string]int64{"input_tokens": 0, "output_tokens": 0}
	if r.Usage != nil {
		in, cached := splitPrompt(*r.Usage)
		usage["input_tokens"], usage["output_tokens"] = in, r.Usage.CompletionTokens
		if cached > 0 {
			usage["cache_read_input_tokens"] = cached
		}
	}
	return map[string]any{
		"id": newID("msg_"), "type": "message", "role": "assistant", "model": r.Model,
		"content": content, "stop_reason": stopReason(ch.FinishReason, len(ch.Message.ToolCalls) > 0),
		"stop_sequence": nil, "usage": usage,
	}, true
}

// translateError carries an OpenAI-shaped error's message over to the
// Messages API's error shape, typed by status as Anthropic types them.
func translateError(status int, raw []byte) map[string]any {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	typ := "api_error"
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusMethodNotAllowed:
		typ = "invalid_request_error"
	case http.StatusUnauthorized:
		typ = "authentication_error"
	case http.StatusForbidden:
		typ = "permission_error"
	case http.StatusNotFound:
		typ = "not_found_error"
	case http.StatusRequestEntityTooLarge:
		typ = "request_too_large"
	case http.StatusTooManyRequests:
		typ = "rate_limit_error"
	case http.StatusServiceUnavailable, 529:
		typ = "overloaded_error"
	}
	return errorBody(typ, msg)
}

func errorBody(typ, msg string) map[string]any {
	return map[string]any{"type": "error", "error": map[string]string{"type": typ, "message": msg}}
}

func newID(prefix string) string {
	var b [12]byte
	rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
