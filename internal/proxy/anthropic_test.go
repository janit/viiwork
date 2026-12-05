package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/janit/viiwork/v2/internal/api/anthropic"
	"github.com/janit/viiwork/v2/meshapi"
)

const messagesReq = `{"model":"m","max_tokens":64,"stream":true,"system":"Be brief.",
 "tools":[{"name":"Bash","description":"run a command","input_schema":{"type":"object"}}],
 "messages":[{"role":"user","content":"list the files"}]}`

// sseEngine streams a text delta, a tool call and usage, as llama-server does.
func sseEngine(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	f := w.(http.Flusher)
	for _, ev := range []string{
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Listing."},"finish_reason":null}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]},"finish_reason":null}]}`,
		`{"id":"c","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"id":"c","model":"m","choices":[],"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`,
		`[DONE]`,
	} {
		io.WriteString(w, "data: "+ev+"\n\n")
		f.Flush()
	}
}

func eventNames(body string) []string {
	var names []string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "event: ") {
			names = append(names, l[len("event: "):])
		}
	}
	return names
}

// The Messages dialect end to end on the origin: the engine is sent an
// OpenAI chat completion on the OpenAI path, the client reads Messages
// events, and the node's own records (counters, prompt history) read OpenAI.
func TestAnthropicLocalStream(t *testing.T) {
	f := newHandlerFx(t)
	eng := newRecEngine(t, sseEngine)
	f.local.add("m", eng.addr())
	f.build()

	rec := f.do(http.MethodPost, "/v1/messages?beta=true", messagesReq)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %v %q", rec.Code, rec.Header(), rec.Body.String())
	}
	got := strings.Join(eventNames(rec.Body.String()), ",")
	want := "message_start,content_block_start,content_block_delta,content_block_stop," +
		"content_block_start,content_block_delta,content_block_stop,message_delta,message_stop"
	if got != want {
		t.Fatalf("events\n got %s\nwant %s\n%s", got, want, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"stop_reason":"tool_use"`) || !strings.Contains(rec.Body.String(), `"input_tokens":30`) {
		t.Fatalf("stop reason or usage missing:\n%s", rec.Body.String())
	}

	body, _ := eng.last()
	var sent struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Tools         []map[string]any `json:"tools"`
		StreamOptions map[string]bool  `json:"stream_options"`
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("engine body %q: %v", body, err)
	}
	if len(sent.Messages) != 2 || sent.Messages[0].Role != "system" || sent.Messages[1].Content != "list the files" ||
		len(sent.Tools) != 1 || !sent.StreamOptions["include_usage"] {
		t.Fatalf("engine body %s", body)
	}
	if got := f.counters.Get("m"); got.Requests != 1 || got.Tokens != 12 {
		t.Errorf("counters = %+v", got)
	}
	evs := f.requestEvents()
	if len(evs) != 2 {
		t.Fatalf("request events = %+v", evs)
	}
	entry, ok := f.log.GetPrompt(evs[0].RequestID)
	if !ok || !strings.Contains(entry.Prompt, "list the files") || !strings.Contains(entry.Output, "Listing.") {
		t.Errorf("prompt entry = %+v, %v", entry, ok)
	}
}

// The engine must have been asked on the chat completions path: an engine
// that speaks Messages natively would otherwise read an OpenAI body as one.
func TestAnthropicEnginePath(t *testing.T) {
	var path string
	f := newHandlerFx(t)
	eng := newRecEngine(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		sseEngine(w, r)
	})
	f.local.add("m", eng.addr())
	f.build()
	f.do(http.MethodPost, "/v1/messages", messagesReq)
	if path != meshapi.PathChatCompletions {
		t.Fatalf("engine asked on %q", path)
	}
}

// A member executing the request receives OpenAI, like any forward.
func TestAnthropicForwardIsOpenAI(t *testing.T) {
	var path string
	f := newHandlerFx(t)
	peer := newRecEngine(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		sseEngine(w, r)
	})
	f.reports.add("P", peer.addr(), time.Now(), peerModel("m", 1, 0))
	f.build()
	rec := f.do(http.MethodPost, "/v1/messages", messagesReq)
	if rec.Code != 200 || path != meshapi.PathChatCompletions {
		t.Fatalf("code %d, peer asked on %q: %s", rec.Code, path, rec.Body.String())
	}
	body, hdr := peer.last()
	if !strings.Contains(body, `"role":"system"`) || hdr.Get(meshapi.HeaderForwarded) != "self" {
		t.Fatalf("forward body %s headers %v", body, hdr)
	}
	if names := eventNames(rec.Body.String()); len(names) == 0 || names[len(names)-1] != "message_stop" {
		t.Fatalf("client events %v", names)
	}
}

func TestAnthropicErrors(t *testing.T) {
	f := newHandlerFx(t).build()
	for _, tc := range []struct {
		name, body string
		code       int
		typ        string
	}{
		{"unknown model", `{"model":"nosuch","max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`, 0, ""},
		{"not json", `{`, 400, "invalid_request_error"},
		{"no messages", `{"model":"m","max_tokens":5,"messages":[]}`, 400, "invalid_request_error"},
	} {
		rec := f.do(http.MethodPost, "/v1/messages", tc.body)
		var e struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Type != "error" || e.Error.Message == "" {
			t.Errorf("%s: %d %q", tc.name, rec.Code, rec.Body.String())
			continue
		}
		if tc.code != 0 && (rec.Code != tc.code || e.Error.Type != tc.typ) {
			t.Errorf("%s: %d %s, want %d %s", tc.name, rec.Code, e.Error.Type, tc.code, tc.typ)
		}
	}
}

// A non-streamed request gets one Messages JSON reply.
func TestAnthropicWhole(t *testing.T) {
	f := newHandlerFx(t)
	f.local.add("m", newRecEngine(t, nil).addr())
	f.build()
	rec := f.do(http.MethodPost, "/v1/messages", `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`)
	var m struct {
		Type    string `json:"type"`
		Content []struct {
			Type, Text string
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Code != 200 {
		t.Fatalf("%d %q: %v", rec.Code, rec.Body.String(), err)
	}
	if m.Type != "message" || len(m.Content) != 1 || m.Content[0].Text != "hi there" || m.StopReason != "end_turn" || m.Usage.OutputTokens != 7 {
		t.Fatalf("reply %+v", m)
	}
}
