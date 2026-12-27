package api

import (
	"encoding/json"
	"strings"
)

// UserTexts is the text of a chat completion request's first and last user
// messages. Content is a string or an array of parts (OpenAI's multimodal
// shape, and what the Messages dialect's translation produces); the text
// parts are joined by a newline and every other part (an image, audio) is
// ignored. Both are empty for a body that does not parse or has no user
// message.
func UserTexts(body []byte) (first, last string) {
	var doc struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return "", ""
	}
	found := false
	for _, m := range doc.Messages {
		if m.Role != "user" {
			continue
		}
		last = contentText(m.Content)
		if !found {
			first, found = last, true
		}
	}
	return first, last
}

// contentText is the text of a message's content, whichever shape it has.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var texts []string
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}
