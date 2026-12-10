package hybrid

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPCallerChat(t *testing.T) {
	var gotBody map[string]any
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"the reply"}}]}`))
	}))
	defer srv.Close()

	c := NewHTTPCaller(srv.URL, nil)
	out, err := c.Call(context.Background(), CallRequest{
		Model: "glm-5.3-flash", Input: "the evidence", Prompt: "judge this", Temperature: 0.7,
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.Text != "the reply" {
		t.Errorf("text = %q", out.Text)
	}
	if gotBody["model"] != "glm-5.3-flash" {
		t.Errorf("body = %v", gotBody)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v", msgs)
	}
	sys, _ := msgs[0].(map[string]any)
	if sys["role"] != "system" || sys["content"] != "judge this" {
		t.Errorf("system message = %v", sys)
	}
	user, _ := msgs[1].(map[string]any)
	if user["role"] != "user" || user["content"] != "the evidence" {
		t.Errorf("user message = %v", user)
	}
	if gotBody["temperature"] != 0.7 {
		t.Errorf("temperature = %v", gotBody["temperature"])
	}
	if gotAuth != "" {
		t.Errorf("authorization = %q", gotAuth)
	}
}

func TestHTTPCallerSystemOne(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"q":{"type":"noul","noul":0.93}},"usage":{"input_tokens":10,"output_tokens":0}}`))
	}))
	defer srv.Close()

	c := NewHTTPCaller(srv.URL, nil)
	out, err := c.Call(context.Background(), CallRequest{
		SystemOne: true, Model: "clef-flash", Input: "the state",
		Question: "is it drift", Criteria: map[string]string{"true": "y", "false": "n"},
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.P != 0.93 {
		t.Errorf("p = %v", out.P)
	}
	if gotBody["model"] != "clef-flash" {
		t.Errorf("body = %v", gotBody)
	}
	qs, _ := gotBody["questions"].(map[string]any)
	q, _ := qs["q"].(map[string]any)
	if q == nil || q["type"] != "noul" || q["instructions"] != "is it drift" {
		t.Errorf("questions = %v", gotBody["questions"])
	}
	if gotBody["state"] != "the state" {
		t.Errorf("state = %v", gotBody["state"])
	}
}

func TestHTTPCallerSystemOneStateIsJSON(t *testing.T) {
	// The input may itself be a JSON document; it is forwarded as the state
	// verbatim when it parses, and as a text state otherwise.
	var states []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		states = append(states, body["state"])
		_, _ = w.Write([]byte(`{"answers":{"q":{"type":"noul","noul":0.1}}}`))
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	for _, in := range []string{`{"from":"ACME"}`, "plain text"} {
		if _, err := c.Call(context.Background(), CallRequest{
			SystemOne: true, Model: "m", Input: in, Question: "q", Criteria: map[string]string{"a": "b"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := states[0].(map[string]any); !ok {
		t.Errorf("json state forwarded as %T", states[0])
	}
	if states[1] != "plain text" {
		t.Errorf("text state forwarded as %v", states[1])
	}
}

func TestHTTPCallerHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"no route"}}`))
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	_, err := c.Call(context.Background(), CallRequest{Model: "m", Prompt: "p"})
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("err = %v, want one naming the status", err)
	}
}

func TestHTTPCallerTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Call(ctx, CallRequest{Model: "m", Prompt: "p"})
	if err == nil {
		t.Fatal("Call succeeded past its deadline")
	}
}

func TestHTTPCallerStreamTees(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		for _, chunk := range []string{"hello ", "world"} {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": chunk}}}})
			_, _ = w.Write(append(append([]byte("data: "), b...), '\n', '\n'))
			f.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	var got []string
	text, err := c.Stream(context.Background(), CallRequest{Model: "m", Prompt: "p"}, func(chunk []byte) {
		got = append(got, string(chunk))
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if text != "hello world" {
		t.Errorf("text = %q", text)
	}
	if len(got) < 2 {
		t.Errorf("sink saw %d chunks, want the two content chunks", len(got))
	}
}

func TestHTTPCallerStreamNonSSE(t *testing.T) {
	// A model that answers a stream request with JSON (no SSE): the text is
	// still collected, the sink sees it once.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"whole"}}]}`))
	}))
	defer srv.Close()
	c := NewHTTPCaller(srv.URL, nil)
	var n int
	text, err := c.Stream(context.Background(), CallRequest{Model: "m", Prompt: "p"}, func([]byte) { n++ })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if text != "whole" || n != 1 {
		t.Errorf("text = %q, sink calls = %d", text, n)
	}
}
