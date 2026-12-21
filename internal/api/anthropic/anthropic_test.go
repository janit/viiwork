package anthropic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decode(t *testing.T, body string) (map[string]any, *bool) {
	t.Helper()
	req, native, err := dialect{}.Decode(httptest.NewRequest("POST", PathMessages, nil), []byte(body))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if native {
		t.Fatal("native: the Messages dialect always translates")
	}
	var out map[string]any
	if err := json.Unmarshal(req.Body, &out); err != nil {
		t.Fatalf("translated body: %v", err)
	}
	if req.Model != out["model"] {
		t.Fatalf("model %q vs body %v", req.Model, out["model"])
	}
	return out, req.Think
}

func TestDecodeConversationWithTools(t *testing.T) {
	out, think := decode(t, `{
	 "model": "qwen4-35b-a3b", "max_tokens": 1024, "stream": true,
	 "system": [{"type":"text","text":"You are Claude Code.","cache_control":{"type":"ephemeral"}},{"type":"text","text":"Be brief."}],
	 "thinking": {"type":"enabled","budget_tokens":4000},
	 "tools": [{"name":"Bash","description":"run","input_schema":{"type":"object","properties":{"command":{"type":"string"}}}},
	           {"type":"web_search_20250305","name":"web_search"}],
	 "tool_choice": {"type":"auto","disable_parallel_tool_use":true},
	 "messages": [
	  {"role":"user","content":"list files"},
	  {"role":"assistant","content":[{"type":"thinking","thinking":"hmm","signature":"x"},{"type":"text","text":"Running ls."},{"type":"tool_use","id":"call_1","name":"Bash","input":{"command":"ls"}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"a.go"}]},{"type":"text","text":"now count them"}]}
	 ]}`)
	if think == nil || !*think {
		t.Fatalf("think = %v, want on for thinking enabled", think)
	}
	msgs := out["messages"].([]any)
	// The text sent with the tool result joins the result (strict templates
	// want the assistant next after tool results).
	want := []string{"system", "user", "assistant", "tool"}
	if len(msgs) != len(want) {
		t.Fatalf("got %d messages, want %d: %v", len(msgs), len(want), msgs)
	}
	for i, m := range msgs {
		if role := m.(map[string]any)["role"]; role != want[i] {
			t.Fatalf("message %d role %v, want %s", i, role, want[i])
		}
	}
	if sys := msgs[0].(map[string]any)["content"]; sys != "You are Claude Code.\n\nBe brief." {
		t.Fatalf("system = %q", sys)
	}
	asst := msgs[2].(map[string]any)
	if asst["content"] != "Running ls." {
		t.Fatalf("assistant content %v (the thinking block must be dropped)", asst["content"])
	}
	call := asst["tool_calls"].([]any)[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if call["id"] != "call_1" || fn["name"] != "Bash" || fn["arguments"] != `{"command":"ls"}` {
		t.Fatalf("tool call %v", call)
	}
	tool := msgs[3].(map[string]any)
	if tool["tool_call_id"] != "call_1" || tool["content"] != "a.go\n\nnow count them" {
		t.Fatalf("tool message %v", tool)
	}
	if tools := out["tools"].([]any); len(tools) != 1 {
		t.Fatalf("server tool kept: %v", tools)
	}
	if out["tool_choice"] != "auto" || out["parallel_tool_calls"] != false {
		t.Fatalf("tool_choice %v parallel %v", out["tool_choice"], out["parallel_tool_calls"])
	}
	if so := out["stream_options"].(map[string]any); so["include_usage"] != true {
		t.Fatalf("stream_options %v", so)
	}
}

// roles lists the translated messages' roles and contents.
func roles(t *testing.T, out map[string]any) ([]string, []any) {
	t.Helper()
	var rs []string
	var cs []any
	for _, m := range out["messages"].([]any) {
		mm := m.(map[string]any)
		rs = append(rs, mm["role"].(string))
		cs = append(cs, mm["content"])
	}
	return rs, cs
}

func eqRoles(a []string, b ...string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Claude Code sends its hook output and reminders as system messages inside
// messages. Mistral's template refuses any system message but the first, so
// each one joins the turn next to it.
func TestDecodeFoldsMidConversationSystem(t *testing.T) {
	out, _ := decode(t, `{"model":"m","max_tokens":10,"system":"prompt","messages":[
	  {"role":"user","content":"hello"},
	  {"role":"system","content":[{"type":"text","text":"hook context"}]}]}`)
	rs, cs := roles(t, out)
	if !eqRoles(rs, "system", "user") || cs[1] != "hello\n\nhook context" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}

	// after a tool result: into the result
	out, _ = decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"ls"},
	  {"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"a.go"}]},
	  {"role":"system","content":"reminder"}]}`)
	rs, cs = roles(t, out)
	if !eqRoles(rs, "user", "assistant", "tool") || cs[2] != "a.go\n\nreminder" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}

	// after an assistant turn: at the start of the next user message
	out, _ = decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"hi"},
	  {"role":"assistant","content":"hello"},
	  {"role":"system","content":"reminder"},
	  {"role":"user","content":"next"}]}`)
	rs, cs = roles(t, out)
	if !eqRoles(rs, "user", "assistant", "user") || cs[2] != "reminder\n\nnext" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}

	// before anything else, with no system prompt: it becomes the prompt
	out, _ = decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"system","content":"first"},
	  {"role":"system","content":"second"},
	  {"role":"user","content":"hi"}]}`)
	rs, cs = roles(t, out)
	if !eqRoles(rs, "system", "user") || cs[0] != "first\n\nsecond" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}

	// before anything else, with a system prompt: it joins the prompt
	out, _ = decode(t, `{"model":"m","max_tokens":10,"system":"prompt","messages":[
	  {"role":"system","content":"more"},
	  {"role":"user","content":"hi"}]}`)
	rs, cs = roles(t, out)
	if !eqRoles(rs, "system", "user") || cs[0] != "prompt\n\nmore" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}

	// after an assistant turn, with no user message after it: a user message
	out, _ = decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"hi"},
	  {"role":"assistant","content":"hello"},
	  {"role":"system","content":"reminder"}]}`)
	rs, cs = roles(t, out)
	if !eqRoles(rs, "user", "assistant", "user") || cs[2] != "reminder" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}
}

// Two user messages in a row become one.
func TestDecodeMergesAdjacentUserMessages(t *testing.T) {
	out, _ := decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"one"},
	  {"role":"user","content":[{"type":"text","text":"two"}]}]}`)
	rs, cs := roles(t, out)
	if !eqRoles(rs, "user") || cs[0] != "one\n\ntwo" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}
	// with an image, the parts are kept
	out, _ = decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"one"},
	  {"role":"user","content":[{"type":"image","source":{"type":"url","url":"http://x/i.png"}},{"type":"text","text":"two"}]}]}`)
	rs, cs = roles(t, out)
	parts, ok := cs[0].([]any)
	if !eqRoles(rs, "user") || !ok || len(parts) != 3 {
		t.Fatalf("roles %v contents %v", rs, cs)
	}
}

// A tool result with an image beside it keeps its user message: a tool
// message carries text only.
func TestDecodeToolResultWithImageKeepsUser(t *testing.T) {
	out, _ := decode(t, `{"model":"m","max_tokens":10,"messages":[
	  {"role":"user","content":"shot"},
	  {"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Shot","input":{}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"done"},
	    {"type":"image","source":{"type":"url","url":"http://x/i.png"}},{"type":"text","text":"see"}]}]}`)
	rs, cs := roles(t, out)
	if !eqRoles(rs, "user", "assistant", "tool", "user") || cs[2] != "done" {
		t.Fatalf("roles %v contents %v", rs, cs)
	}
}

func TestDecodeImageAndNoThinking(t *testing.T) {
	out, think := decode(t, `{"model":"m","max_tokens":10,"messages":[{"role":"user","content":[
	  {"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}},{"type":"text","text":"what is this"}]}]}`)
	if think != nil {
		t.Fatalf("think = %v, want unset", *think)
	}
	parts := out["messages"].([]any)[0].(map[string]any)["content"].([]any)
	img := parts[0].(map[string]any)["image_url"].(map[string]any)["url"]
	if img != "data:image/png;base64,AAAA" {
		t.Fatalf("image url %v", img)
	}
	if _, ok := out["stream_options"]; ok {
		t.Fatal("stream_options on a non-streamed request")
	}
}

func TestDecodeRejectsEmpty(t *testing.T) {
	if _, _, err := (dialect{}).Decode(nil, []byte(`{"model":"m","messages":[]}`)); err == nil {
		t.Fatal("no error for a request without messages")
	}
	if _, _, err := (dialect{}).Decode(nil, []byte(`not json`)); err == nil {
		t.Fatal("no error for a body that is not JSON")
	}
}

type sseEvent struct {
	name string
	data map[string]any
}

func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var evs []sseEvent
	for _, frame := range strings.Split(strings.TrimSpace(body), "\n\n") {
		var ev sseEvent
		for _, l := range strings.Split(frame, "\n") {
			switch {
			case strings.HasPrefix(l, "event: "):
				ev.name = l[len("event: "):]
			case strings.HasPrefix(l, "data: "):
				if err := json.Unmarshal([]byte(l[len("data: "):]), &ev.data); err != nil {
					t.Fatalf("event data %q: %v", l, err)
				}
			}
		}
		if ev.name != "" && ev.data["type"] != ev.name {
			t.Fatalf("event %s carries type %v", ev.name, ev.data["type"])
		}
		evs = append(evs, ev)
	}
	return evs
}

// stream writes the upstream SSE in awkward pieces, as a backend would.
func stream(t *testing.T, upstream string, pieces int) []sseEvent {
	t.Helper()
	rec := httptest.NewRecorder()
	w := newWriter(rec)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	step := len(upstream)/pieces + 1
	for i := 0; i < len(upstream); i += step {
		end := min(i+step, len(upstream))
		w.Write([]byte(upstream[i:end]))
	}
	w.Finish()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return parseSSE(t, rec.Body.String())
}

func chunk(delta string, finish string) string {
	f := "null"
	if finish != "" {
		f = `"` + finish + `"`
	}
	return `data: {"id":"c","model":"qwen4-35b-a3b","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + f + `}]}` + "\n\n"
}

func TestStreamThinkingTextAndTools(t *testing.T) {
	up := chunk(`{"role":"assistant","reasoning_content":"Let me "}`, "") +
		chunk(`{"reasoning_content":"think."}`, "") +
		chunk(`{"content":"I'll look."}`, "") +
		chunk(`{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Bash","arguments":""}}]}`, "") +
		chunk(`{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":"}}]}`, "") +
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"{\"command\":\"ls\"}"}}]}`, "") +
		chunk(`{"tool_calls":[{"index":1,"function":{"arguments":"\"a.go\"}"}}]}`, "") +
		chunk(`{}`, "tool_calls") +
		`data: {"id":"c","model":"qwen4-35b-a3b","choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":1000}}}` + "\n\n" +
		"data: [DONE]\n\n"
	for _, pieces := range []int{1, 7, 97} {
		evs := stream(t, up, pieces)
		var names []string
		for _, e := range evs {
			names = append(names, e.name)
		}
		got := strings.Join(names, ",")
		want := "message_start," +
			"content_block_start,content_block_delta,content_block_delta,content_block_delta,content_block_stop," + // thinking + signature
			"content_block_start,content_block_delta,content_block_stop," + // text
			"content_block_start,content_block_delta,content_block_stop," + // Bash
			"content_block_start,content_block_delta,content_block_stop," + // Read
			"message_delta,message_stop"
		if got != want {
			t.Fatalf("pieces=%d events\n got %s\nwant %s", pieces, got, want)
		}
		if m := evs[0].data["message"].(map[string]any); m["model"] != "qwen4-35b-a3b" {
			t.Fatalf("message_start model %v", m["model"])
		}
		bash := evs[9].data["content_block"].(map[string]any)
		if bash["id"] != "call_a" || bash["name"] != "Bash" || evs[9].data["index"] != float64(2) {
			t.Fatalf("first tool block %v", evs[9].data)
		}
		if pj := evs[10].data["delta"].(map[string]any)["partial_json"]; pj != `{"command":"ls"}` {
			t.Fatalf("Bash input %v", pj)
		}
		if pj := evs[13].data["delta"].(map[string]any)["partial_json"]; pj != `{"path":"a.go"}` {
			t.Fatalf("Read input %v", pj)
		}
		md := evs[len(evs)-2].data
		if r := md["delta"].(map[string]any)["stop_reason"]; r != "tool_use" {
			t.Fatalf("stop_reason %v", r)
		}
		u := md["usage"].(map[string]any)
		if u["input_tokens"] != float64(200) || u["cache_read_input_tokens"] != float64(1000) || u["output_tokens"] != float64(40) {
			t.Fatalf("usage %v", u)
		}
	}
}

func TestStreamCutShortEndsWithError(t *testing.T) {
	evs := stream(t, chunk(`{"content":"Hello"}`, ""), 1)
	last := evs[len(evs)-1]
	if last.name != "error" {
		t.Fatalf("last event %s, want error", last.name)
	}
	if evs[len(evs)-2].name != "content_block_stop" {
		t.Fatalf("open block not closed before the error: %v", evs)
	}
}

func TestStreamLengthStop(t *testing.T) {
	evs := stream(t, chunk(`{"content":"Hi"}`, "length")+"data: [DONE]\n\n", 3)
	md := evs[len(evs)-2].data
	if r := md["delta"].(map[string]any)["stop_reason"]; r != "max_tokens" {
		t.Fatalf("stop_reason %v", r)
	}
}

func TestWholeReply(t *testing.T) {
	rec := httptest.NewRecorder()
	w := newWriter(rec)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "999")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"id":"x","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"Hello","reasoning_content":"hm",` +
		`"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]},"finish_reason":"tool_calls"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	w.Finish()
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	if rec.Header().Get("Content-Length") != itoa(rec.Body.Len()) {
		t.Fatalf("Content-Length %s for %d bytes", rec.Header().Get("Content-Length"), rec.Body.Len())
	}
	content := got["content"].([]any)
	if len(content) != 3 || content[0].(map[string]any)["type"] != "thinking" || content[1].(map[string]any)["text"] != "Hello" {
		t.Fatalf("content %v", content)
	}
	tool := content[2].(map[string]any)
	if tool["type"] != "tool_use" || tool["input"].(map[string]any)["command"] != "ls" {
		t.Fatalf("tool block %v", tool)
	}
	if got["stop_reason"] != "tool_use" || got["type"] != "message" {
		t.Fatalf("reply %v", got)
	}
}

func TestErrorReply(t *testing.T) {
	rec := httptest.NewRecorder()
	w := newWriter(rec)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	w.Write([]byte(`{"error":{"message":"model x is not served","type":"server_error"}}`))
	w.Finish()
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("status %d, headers %v", rec.Code, rec.Header())
	}
	var got struct {
		Type  string
		Error struct{ Type, Message string }
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Type != "error" || got.Error.Type != "overloaded_error" || got.Error.Message != "model x is not served" {
		t.Fatalf("error body %s", rec.Body)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
