package hybrid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// StatusError is a leg's failure that carried an HTTP status from the node's
// API. The backend reads it to tell a capacity refusal (429/503 — the mesh
// busy, answer the client's own refusal so the node's retry path engages)
// from a hard failure (502).
type StatusError struct {
	Status int
	Err    error
}

func (e *StatusError) Error() string { return e.Err.Error() }
func (e *StatusError) Unwrap() error { return e.Err }

// maxStepBody bounds what is read from one leg's reply. A judge's answer is
// a completion, not a model file; the cap keeps a misrouted request from
// filling the backend's memory.
const maxStepBody = 32 << 20

// HTTPCaller is the Caller against a viiwork node's API: the chat leg POSTs
// /v1/chat/completions, the decision leg POST /v1/systemone, and the mesh
// routes each to whichever host holds the model.
type HTTPCaller struct {
	baseURL string
	client  *http.Client
}

// NewHTTPCaller builds the caller against a node's base URL (e.g.
// http://127.0.0.1:8086). A nil client gets one with no overall timeout:
// every call is bounded by the step's own context deadline.
func NewHTTPCaller(baseURL string, client *http.Client) *HTTPCaller {
	if client == nil {
		client = &http.Client{Transport: &http.Transport{
			MaxIdleConnsPerHost: 4,
			// No proxy: a leg's call must never leave through an
			// environment's HTTP_PROXY to reach the node's own API.
			Proxy: nil,
		}}
	}
	return &HTTPCaller{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

// Call runs one leg and returns its whole result.
func (c *HTTPCaller) Call(ctx context.Context, req CallRequest) (CallResult, error) {
	if req.SystemOne {
		return c.systemOne(ctx, req)
	}
	return c.chat(ctx, req)
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c *HTTPCaller) chat(ctx context.Context, req CallRequest) (CallResult, error) {
	body := map[string]any{
		"model":    req.Model,
		"messages": []chatMessage{{Role: "system", Content: req.Prompt}, {Role: "user", Content: req.Input}},
	}
	if req.Temperature != 0 {
		body["temperature"] = req.Temperature
	}
	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if err := c.post(ctx, "/v1/chat/completions", body, &out); err != nil {
		return CallResult{}, err
	}
	if len(out.Choices) == 0 {
		return CallResult{}, fmt.Errorf("chat leg %s: no choices in the reply", req.Model)
	}
	return CallResult{Text: out.Choices[0].Message.Content}, nil
}

func (c *HTTPCaller) systemOne(ctx context.Context, req CallRequest) (CallResult, error) {
	// The state is the input: forwarded as the JSON document it is when it
	// parses, and as text otherwise. llama.cpp's decision endpoint takes
	// whatever the body carries; viiwork reads only the model.
	var state any
	if err := json.Unmarshal([]byte(req.Input), &state); err != nil {
		state = req.Input
	}
	if len(req.Choices) > 0 {
		return c.choice(ctx, req, state)
	}
	body := map[string]any{
		"model": req.Model,
		"state": state,
		"questions": map[string]any{
			"q": map[string]any{
				"type":         "noul",
				"instructions": req.Question,
				"criteria":     req.Criteria,
			},
		},
	}
	var out struct {
		Answers map[string]struct {
			Type string   `json:"type"`
			Noul *float64 `json:"noul"`
		} `json:"answers"`
	}
	if err := c.post(ctx, "/v1/systemone", body, &out); err != nil {
		return CallResult{}, err
	}
	a, ok := out.Answers["q"]
	if !ok || a.Noul == nil {
		return CallResult{}, fmt.Errorf("decision leg %s: no noul answer for the question", req.Model)
	}
	return CallResult{P: *a.Noul}, nil
}

// choice asks the decision leg one choice question: which of req.Choices'
// labels fits. An answer naming a label that was not offered is an error, so
// a template never routes on a word the rules do not know.
func (c *HTTPCaller) choice(ctx context.Context, req CallRequest, state any) (CallResult, error) {
	body := map[string]any{
		"model": req.Model,
		"state": state,
		"questions": map[string]any{
			"q": map[string]any{
				"type":         "choice",
				"instructions": req.Question,
				"criteria":     req.Choices,
			},
		},
	}
	var out struct {
		Answers map[string]struct {
			Type          string             `json:"type"`
			Choice        string             `json:"choice"`
			Probabilities map[string]float64 `json:"probabilities"`
			Confidence    float64            `json:"confidence"`
		} `json:"answers"`
	}
	if err := c.post(ctx, "/v1/systemone", body, &out); err != nil {
		return CallResult{}, err
	}
	a, ok := out.Answers["q"]
	if !ok || a.Choice == "" {
		return CallResult{}, fmt.Errorf("decision leg %s: no choice answer for the question", req.Model)
	}
	if _, offered := req.Choices[a.Choice]; !offered {
		return CallResult{}, fmt.Errorf("decision leg %s: answered %q, which is not one of the choices", req.Model, a.Choice)
	}
	return CallResult{Choice: a.Choice, Probabilities: a.Probabilities, Confidence: a.Confidence}, nil
}

// Stream runs the chat leg as a streaming request, tees every content chunk
// to sink as it arrives, and returns the whole text.
func (c *HTTPCaller) Stream(ctx context.Context, req CallRequest, sink func(chunk []byte)) (string, error) {
	body := map[string]any{
		"model":    req.Model,
		"messages": []chatMessage{{Role: "system", Content: req.Prompt}, {Role: "user", Content: req.Input}},
		"stream":   true,
	}
	if req.Temperature != 0 {
		body["temperature"] = req.Temperature
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("chat leg %s: %w", req.Model, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", &StatusError{Status: resp.StatusCode,
			Err: fmt.Errorf("chat leg %s: HTTP %d: %s", req.Model, resp.StatusCode, strings.TrimSpace(string(raw)))}
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		// A model that answered a stream request with JSON: collect it whole.
		var out struct {
			Choices []struct {
				Message chatMessage `json:"message"`
			} `json:"choices"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxStepBody)).Decode(&out); err != nil {
			return "", fmt.Errorf("chat leg %s: %w", req.Model, err)
		}
		if len(out.Choices) == 0 {
			return "", fmt.Errorf("chat leg %s: no choices in the reply", req.Model)
		}
		text := out.Choices[0].Message.Content
		sink([]byte(text))
		return text, nil
	}
	return c.readSSE(resp.Body, req.Model, sink)
}

// readSSE parses an OpenAI chat completion stream: data: lines carrying
// choices[].delta.content, ending at data: [DONE]. The sink sees every
// content chunk exactly as the model produced it.
func (c *HTTPCaller) readSSE(r io.Reader, model string, sink func(chunk []byte)) (string, error) {
	var text strings.Builder
	buf := make([]byte, 0, 8192)
	chunkBuf := make([]byte, 0, 4096)
	readBuf := make([]byte, 4096)
	for {
		n, err := r.Read(readBuf)
		if n > 0 {
			buf = append(buf, readBuf[:n]...)
			for {
				line, rest, ok := cutLine(buf)
				if !ok {
					break
				}
				buf = rest
				line = bytes.TrimSpace(line)
				if !bytes.HasPrefix(line, []byte("data:")) {
					continue
				}
				data := bytes.TrimSpace(line[len("data:"):])
				if len(data) == 0 {
					continue
				}
				if string(data) == "[DONE]" {
					return text.String(), nil
				}
				var ev struct {
					Choices []struct {
						Delta struct {
							Content string `json:"content"`
						} `json:"delta"`
					} `json:"choices"`
				}
				if json.Unmarshal(data, &ev) != nil {
					continue // a comment or a ping: not this model's business
				}
				for _, ch := range ev.Choices {
					if ch.Delta.Content == "" {
						continue
					}
					chunkBuf = append(chunkBuf[:0], ch.Delta.Content...)
					sink(chunkBuf)
					text.Write(chunkBuf)
				}
			}
		}
		if err == io.EOF {
			return text.String(), nil
		}
		if err != nil {
			return text.String(), fmt.Errorf("chat leg %s: stream: %w", model, err)
		}
	}
}

// cutLine splits at the first \n, reporting whether one was found.
func cutLine(b []byte) (line, rest []byte, ok bool) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i], b[i+1:], true
	}
	return nil, nil, false
}

func (c *HTTPCaller) post(ctx context.Context, path string, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxStepBody))
	if err != nil {
		return fmt.Errorf("%s: reading the reply: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return &StatusError{Status: resp.StatusCode,
			Err: fmt.Errorf("%s: HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: decoding the reply: %w", path, err)
	}
	return nil
}

// forwardHeaders are the client's request headers a passthrough forward
// carries: the session keys, so the mesh keeps a session's turns on one warm
// KV cache through the hybrid exactly as it would without it.
var forwardHeaders = []string{"X-Session-Affinity", "X-Session-Id"}

// Forward sends a client's whole chat completion request to model through
// the node's API — the passthrough step — with only the model name
// rewritten, and returns the node's response unread: the caller relays its
// status, headers and body (SSE included) and closes it.
//
// sessionKey, when the client sent no session header, goes as
// X-Session-Affinity so the mesh keeps the conversation on one host and
// that host's KV cache is reused turn after turn.
func (c *HTTPCaller) Forward(ctx context.Context, model string, body []byte, hdr http.Header, strip []string, sessionKey string) (*http.Response, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("passthrough %s: the request is not a JSON object: %w", model, err)
	}
	name, _ := json.Marshal(model)
	doc["model"] = name
	if len(strip) > 0 && len(doc["messages"]) > 0 {
		msgs, err := stripUserWords(doc["messages"], strip)
		if err != nil {
			return nil, fmt.Errorf("passthrough %s: messages: %w", model, err)
		}
		doc["messages"] = msgs
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := false
	for _, k := range forwardHeaders {
		if v := hdr.Get(k); v != "" {
			req.Header.Set(k, v)
			client = true
		}
	}
	if !client && sessionKey != "" {
		req.Header.Set("X-Session-Affinity", sessionKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("passthrough %s: %w", model, err)
	}
	return resp, nil
}

// stripUserWords removes every occurrence of the words from the text of each
// user message (a string, or the text parts of an array of parts) and leaves
// everything else in the messages byte for byte.
func stripUserWords(raw json.RawMessage, words []string) (json.RawMessage, error) {
	var msgs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return nil, err
	}
	clean := func(s string) string {
		for _, w := range words {
			s = strings.ReplaceAll(s, w, "")
		}
		return strings.TrimSpace(s)
	}
	for _, m := range msgs {
		var role string
		if json.Unmarshal(m["role"], &role) != nil || role != "user" || len(m["content"]) == 0 {
			continue
		}
		var text string
		if json.Unmarshal(m["content"], &text) == nil {
			m["content"], _ = json.Marshal(clean(text))
			continue
		}
		var parts []map[string]json.RawMessage
		if json.Unmarshal(m["content"], &parts) != nil {
			continue
		}
		for _, p := range parts {
			var typ, t string
			if json.Unmarshal(p["type"], &typ) == nil && typ == "text" && json.Unmarshal(p["text"], &t) == nil {
				p["text"], _ = json.Marshal(clean(t))
			}
		}
		m["content"], _ = json.Marshal(parts)
	}
	return json.Marshal(msgs)
}
