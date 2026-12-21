// Package anthropic is the Anthropic Messages API dialect (contract C8): the
// shape Claude Code and the clients built on it speak.
//
// It translates at the edge and only there. A request to /v1/messages is
// decoded into an OpenAI chat completions body on the node the client
// reached; routing, aliases, the queue and forwarding see nothing else, and
// a member that executes the request receives OpenAI like any other forward.
// The reply is translated back by a writer the handler puts in front of the
// client (response.go), outside the node's capture, so prompt history, usage
// and performance samples keep reading OpenAI.
//
// What does not translate is dropped rather than approximated: thinking
// blocks a client sends back (the signature is Anthropic's, and the engines
// have no use for it), cache_control hints, server tools with no input
// schema, and metadata.
package anthropic

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/janit/viiwork/v2/internal/api"
)

// PathMessages is the Messages API's path.
const PathMessages = "/v1/messages"

type dialect struct{}

func init() { api.Register(dialect{}) }

func (dialect) Name() string    { return "anthropic" }
func (dialect) Paths() []string { return []string{PathMessages} }

func (dialect) WrapResponse(w http.ResponseWriter) api.ResponseWriter { return newWriter(w) }

type request struct {
	Model         string          `json:"model"`
	System        json.RawMessage `json:"system"`
	Messages      []message       `json:"messages"`
	MaxTokens     int             `json:"max_tokens"`
	Temperature   *float64        `json:"temperature"`
	TopP          *float64        `json:"top_p"`
	TopK          *int            `json:"top_k"`
	StopSequences []string        `json:"stop_sequences"`
	Stream        bool            `json:"stream"`
	Tools         []tool          `json:"tools"`
	ToolChoice    *toolChoice     `json:"tool_choice"`
	Thinking      *struct {
		Type string `json:"type"`
	} `json:"thinking"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type toolChoice struct {
	Type                   string `json:"type"`
	Name                   string `json:"name"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use"`
}

// The OpenAI side. Content is a string, a part list, or null for an
// assistant turn that only calls tools.
type oaMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type oaRequest struct {
	Model             string         `json:"model"`
	Messages          []oaMessage    `json:"messages"`
	MaxTokens         int            `json:"max_tokens,omitempty"`
	Temperature       *float64       `json:"temperature,omitempty"`
	TopP              *float64       `json:"top_p,omitempty"`
	TopK              *int           `json:"top_k,omitempty"`
	Stop              []string       `json:"stop,omitempty"`
	Stream            bool           `json:"stream,omitempty"`
	StreamOptions     *streamOptions `json:"stream_options,omitempty"`
	Tools             []oaTool       `json:"tools,omitempty"`
	ToolChoice        any            `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool          `json:"parallel_tool_calls,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

var errNoMessages = errors.New("anthropic: no messages")

// Decode translates a Messages request into an OpenAI chat completions body.
//
// The think extension follows the request's thinking setting: enabled (or
// adaptive) turns it on, so the model's reasoning reaches the client as
// thinking blocks; anything else leaves it off, and the node hides reasoning
// as it does for an OpenAI client that did not ask.
func (dialect) Decode(_ *http.Request, body []byte) (api.Request, bool, error) {
	var in request
	if err := json.Unmarshal(body, &in); err != nil {
		return api.Request{}, false, err
	}
	if len(in.Messages) == 0 {
		return api.Request{}, false, errNoMessages
	}
	out := oaRequest{
		Model:       in.Model,
		MaxTokens:   in.MaxTokens,
		Temperature: in.Temperature,
		TopP:        in.TopP,
		TopK:        in.TopK,
		Stop:        in.StopSequences,
		Stream:      in.Stream,
	}
	if in.Stream {
		// Usage is the only place the reply's token counts come from, and
		// asking for it here means the node never strips it.
		out.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	if sys := systemText(in.System); sys != "" {
		out.Messages = append(out.Messages, oaMessage{Role: "system", Content: sys})
	}
	var conv []oaMessage
	for _, m := range in.Messages {
		msgs, err := translateMessage(m)
		if err != nil {
			return api.Request{}, false, err
		}
		conv = append(conv, msgs...)
	}
	out.Messages = foldForStrictTemplates(out.Messages, conv)
	for _, t := range in.Tools {
		if len(t.InputSchema) == 0 {
			continue // a server tool (web search and the like): nothing runs it here
		}
		var ot oaTool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.InputSchema
		out.Tools = append(out.Tools, ot)
	}
	if tc := in.ToolChoice; tc != nil && len(out.Tools) > 0 {
		switch tc.Type {
		case "auto":
			out.ToolChoice = "auto"
		case "any":
			out.ToolChoice = "required"
		case "none":
			out.ToolChoice = "none"
		case "tool":
			out.ToolChoice = map[string]any{"type": "function", "function": map[string]string{"name": tc.Name}}
		}
		if tc.DisableParallelToolUse {
			f := false
			out.ParallelToolCalls = &f
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return api.Request{}, false, err
	}
	var think *bool
	if in.Thinking != nil {
		on := in.Thinking.Type == "enabled" || in.Thinking.Type == "adaptive"
		think = &on
	}
	return api.Request{Model: in.Model, Body: encoded, Think: think}, false, nil
}

// systemText joins a system prompt given as a string or as text blocks.
func systemText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type != "text" || bl.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(bl.Text)
	}
	return b.String()
}

// translateMessage turns one Messages turn into one or more OpenAI messages.
// A user turn's tool results become tool messages, ahead of whatever else the
// turn says, since OpenAI wants them straight after the assistant's calls.
func translateMessage(m message) ([]oaMessage, error) {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return []oaMessage{{Role: m.Role, Content: s}}, nil
	}
	var blocks []block
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return nil, err
	}
	var out []oaMessage
	var parts []oaPart
	var calls []oaToolCall
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, oaPart{Type: "text", Text: b.Text})
		case "image":
			if u := imageURL(b); u != "" {
				parts = append(parts, oaPart{Type: "image_url", ImageURL: &oaImageURL{URL: u}})
			}
		case "document":
			if b.Source != nil && b.Source.Type == "text" {
				parts = append(parts, oaPart{Type: "text", Text: b.Source.Data})
			}
		case "tool_use":
			var c oaToolCall
			c.ID, c.Type = b.ID, "function"
			c.Function.Name = b.Name
			c.Function.Arguments = "{}"
			if len(b.Input) > 0 && string(b.Input) != "null" {
				c.Function.Arguments = string(b.Input)
			}
			calls = append(calls, c)
		case "tool_result":
			out = append(out, oaMessage{Role: "tool", ToolCallID: b.ToolUseID, Content: toolResultText(b.Content)})
		}
		// thinking and redacted_thinking: dropped, see the package comment.
	}
	// Text sent in the same turn as tool results (Claude Code puts a loaded
	// skill or its reminders there) goes into the last result rather than a
	// user message after it: a strict template (Mistral's) wants the
	// assistant next after tool results. A turn with an image keeps its user
	// message, since a tool message carries text only.
	if len(out) > 0 && len(calls) == 0 && len(parts) > 0 && textOnly(parts) {
		last := &out[len(out)-1]
		last.Content = joinNonEmpty(last.Content.(string), joinText(parts))
		return out, nil
	}
	if len(parts) > 0 || len(calls) > 0 {
		msg := oaMessage{Role: m.Role, ToolCalls: calls}
		switch {
		case len(parts) == 0:
			msg.Content = nil
		case textOnly(parts):
			msg.Content = joinText(parts)
		default:
			msg.Content = parts
		}
		out = append(out, msg)
	}
	return out, nil
}

func imageURL(b block) string {
	if b.Source == nil {
		return ""
	}
	switch b.Source.Type {
	case "base64":
		return "data:" + b.Source.MediaType + ";base64," + b.Source.Data
	case "url":
		return b.Source.URL
	}
	return ""
}

// toolResultText is a tool result's content as text. An image inside a
// result has no place in an OpenAI tool message and is named instead.
func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return string(raw)
	}
	var b strings.Builder
	for _, bl := range blocks {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		switch bl.Type {
		case "text":
			b.WriteString(bl.Text)
		case "image":
			b.WriteString("[image]")
		}
	}
	return b.String()
}

func textOnly(parts []oaPart) bool {
	for _, p := range parts {
		if p.Type != "text" {
			return false
		}
	}
	return true
}

func joinText(parts []oaPart) string {
	if len(parts) == 1 {
		return parts[0].Text
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

// foldForStrictTemplates appends the conversation to the leading messages
// (the system prompt, if any) in a shape every chat template accepts.
// Messages API clients send what OpenAI templates do not all take: Claude
// Code sends system messages in the middle of a conversation (its hook
// output and reminders), which Mistral's template refuses outright, and
// separate user turns can end up next to each other once those are folded.
// So: a system message before the first other message joins the leading
// system prompt; a later one is added to the user or tool message before it,
// or to the next user message when it follows an assistant turn; and two
// user messages in a row become one.
func foldForStrictTemplates(head, conv []oaMessage) []oaMessage {
	out := head
	var pending []string
	for _, m := range conv {
		if m.Role == "system" {
			text := contentText(m.Content)
			if text == "" {
				continue
			}
			switch {
			case len(out) == len(head) && len(head) > 0 && head[0].Role == "system":
				out[0].Content = joinNonEmpty(contentText(out[0].Content), text)
			case len(out) == len(head):
				out = append(out, oaMessage{Role: "system", Content: text})
				head = out
			case out[len(out)-1].Role == "user" || out[len(out)-1].Role == "tool":
				appendText(&out[len(out)-1], text)
			default:
				pending = append(pending, text)
			}
			continue
		}
		if m.Role == "user" && len(pending) > 0 {
			prependText(&m, strings.Join(pending, "\n\n"))
			pending = nil
		}
		if m.Role == "user" && len(out) > len(head) && out[len(out)-1].Role == "user" {
			mergeUser(&out[len(out)-1], m)
			continue
		}
		out = append(out, m)
	}
	if len(pending) > 0 {
		out = append(out, oaMessage{Role: "user", Content: strings.Join(pending, "\n\n")})
	}
	return out
}

// contentText is a message's text: its string content, or its text parts
// joined.
func contentText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []oaPart:
		var texts []oaPart
		for _, p := range v {
			if p.Type == "text" {
				texts = append(texts, p)
			}
		}
		return joinText(texts)
	}
	return ""
}

func joinNonEmpty(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n\n" + b
}

// appendText adds text at the end of a message's content.
func appendText(m *oaMessage, text string) {
	if parts, ok := m.Content.([]oaPart); ok {
		m.Content = append(parts, oaPart{Type: "text", Text: text})
		return
	}
	s, _ := m.Content.(string)
	m.Content = joinNonEmpty(s, text)
}

// prependText adds text at the start of a message's content.
func prependText(m *oaMessage, text string) {
	if parts, ok := m.Content.([]oaPart); ok {
		m.Content = append([]oaPart{{Type: "text", Text: text}}, parts...)
		return
	}
	s, _ := m.Content.(string)
	m.Content = joinNonEmpty(text, s)
}

// mergeUser adds a user message's content to the user message before it.
func mergeUser(into *oaMessage, m oaMessage) {
	if parts, ok := m.Content.([]oaPart); ok {
		if s, ok := into.Content.(string); ok {
			into.Content = append([]oaPart{{Type: "text", Text: s}}, parts...)
			return
		}
		into.Content = append(into.Content.([]oaPart), parts...)
		return
	}
	appendText(into, contentText(m.Content))
}
