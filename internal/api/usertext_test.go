package api

import "testing"

func TestUserTexts(t *testing.T) {
	for _, tc := range []struct{ name, body, first, last string }{
		{"string", `{"messages":[{"role":"user","content":"Hello"}]}`, "Hello", "Hello"},
		{"first and last", `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"a"},{"role":"assistant","content":"b"},{"role":"user","content":"c"},{"role":"tool","content":"t"}]}`, "a", "c"},
		{"parts", `{"messages":[{"role":"user","content":[{"type":"text","text":"Hello"},{"type":"image_url","image_url":{"url":"x"}},{"type":"text","text":"world"}]}]}`, "Hello\nworld", "Hello\nworld"},
		{"parts then string", `{"messages":[{"role":"user","content":[{"type":"text","text":"the task"}]},{"role":"user","content":"later"}]}`, "the task", "later"},
		{"image only", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`, "", ""},
		{"part with no type", `{"messages":[{"role":"user","content":[{"text":"x"},{"type":"text","text":""},{"type":"text","text":"y"}]}]}`, "y", "y"},
		{"null and missing content", `{"messages":[{"role":"user","content":null},{"role":"user"}]}`, "", ""},
		{"content of another shape", `{"messages":[{"role":"user","content":7}]}`, "", ""},
		{"empty first user message", `{"messages":[{"role":"user","content":""},{"role":"user","content":"b"}]}`, "", "b"},
		{"no user", `{"messages":[{"role":"system","content":"x"}]}`, "", ""},
		{"no messages", `{}`, "", ""},
		{"not json", `{`, "", ""},
	} {
		first, last := UserTexts([]byte(tc.body))
		if first != tc.first || last != tc.last {
			t.Errorf("%s: got %q, %q, want %q, %q", tc.name, first, last, tc.first, tc.last)
		}
	}
}
