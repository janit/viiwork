package backendhttp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRelay(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header: http.Header{
			"Content-Type": {"text/event-stream"},
			"Retry-After":  {"7"},
			"X-Other":      {"not relayed"},
		},
		Body: io.NopCloser(strings.NewReader("data: x\n\n")),
	}
	rec := httptest.NewRecorder()
	Relay(rec, resp)
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != "data: x\n\n" {
		t.Errorf("status %d, body %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("Content-Type") != "text/event-stream" || h.Get("Retry-After") != "7" || h.Get("X-Other") != "" {
		t.Errorf("headers = %v", h)
	}
	if !rec.Flushed {
		t.Error("a relayed read must be flushed")
	}
}
