// Package remote is the remote engine's backend, the `viiwork remote-backend`
// subcommand: a forwarding proxy that serves one mesh model from an
// OpenAI-compatible server somewhere else (a rented GPU behind TLS, a hosted
// API, a box that is not a node).
//
// It binds 127.0.0.1 only, like every backend, and answers /health itself.
// Every POST under /v1/ is sent to the upstream with one change: the JSON
// body's "model" is rewritten to the upstream's model name. The reply is
// relayed as it arrives, streams included, with its "model" set back to the
// mesh name, so a client that checks the echo sees the name it asked for. It holds
// `parallel` slots, and a request that finds none free is refused 429 at
// once, so the node's routing retries it elsewhere before the first byte.
//
// Nothing of the client's or the mesh's request headers is forwarded: the
// upstream request carries a content type, an Accept, and the upstream's own
// key (read from the environment, never from the config file).
package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/httpjson"
)

// MaxBody bounds a request body. Image inputs are the large case.
const MaxBody = 32 << 20

// Config is one backend.
type Config struct {
	Listen   string // 127.0.0.1:port
	Name     string // the mesh model this backend serves
	BaseURL  string // upstream OpenAI-compatible base, e.g. https://host/v1
	Model    string // the upstream's name for the model
	APIKey   string // sent as Authorization: Bearer; empty sends none
	Parallel int
	// HeaderTimeout bounds the wait for the upstream's response headers,
	// which covers queueing and prefill there. A body is never cut.
	HeaderTimeout time.Duration
	Logf          func(format string, a ...any)
}

// CheckBaseURL is the rule the engine and the backend share: http or https,
// a host, no credentials in the URL (keys go in the environment).
func CheckBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%q: scheme must be http or https", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("%q: no host", raw)
	}
	if u.User != nil {
		return errors.New("credentials in the URL; name an environment variable in remote.api_key_env instead")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q: no query or fragment", raw)
	}
	return nil
}

// Server is one running backend.
type Server struct {
	cfg    Config
	base   string
	slots  chan struct{}
	client *http.Client
}

// New checks the config and builds the server.
func New(cfg Config) (*Server, error) {
	if cfg.Name == "" || cfg.Model == "" {
		return nil, errors.New("name and model are required")
	}
	if err := CheckBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(cfg.Listen)
	if err != nil || host != "127.0.0.1" {
		return nil, fmt.Errorf("listen %q: must be 127.0.0.1:PORT", cfg.Listen)
	}
	if cfg.Parallel < 1 {
		cfg.Parallel = 1
	}
	if cfg.HeaderTimeout <= 0 {
		cfg.HeaderTimeout = 5 * time.Minute
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = cfg.HeaderTimeout
	tr.MaxIdleConnsPerHost = cfg.Parallel
	// The upstream's own compression would reach a client that never asked
	// for it; ask for none.
	tr.DisableCompression = true
	return &Server{
		cfg:    cfg,
		base:   strings.TrimRight(cfg.BaseURL, "/"),
		slots:  make(chan struct{}, cfg.Parallel),
		client: &http.Client{Transport: tr},
	}, nil
}

// Run serves until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	s.cfg.Logf("remote %s -> %s (%s), %d slots", s.cfg.Name, s.base, s.cfg.Model, cap(s.slots))
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		<-errCh
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Handler is /health, /v1/models and every POST under /v1/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]any{"status": "ok", "model": s.cfg.Name})
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]any{"object": "list", "data": []map[string]any{
			{"id": s.cfg.Name, "object": "model", "owned_by": "remote"},
		}})
	})
	mux.HandleFunc("POST /v1/", s.forward)
	return mux
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.Header().Set("Retry-After", "1")
		httpjson.ErrorCode(w, http.StatusTooManyRequests, "server_error", "slots_full",
			fmt.Sprintf("%s: all %d slots busy", s.cfg.Name, cap(s.slots)))
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, "invalid_request_error", "reading the request: "+err.Error())
		return
	}
	body, err = rewriteModel(body, s.cfg.Model)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.base+strings.TrimPrefix(r.URL.Path, "/v1"), bytes.NewReader(body))
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	if s.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
	}
	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		if r.Context().Err() != nil {
			return // the client left; nothing to answer
		}
		s.cfg.Logf("remote %s: %s: %v", s.cfg.Name, r.URL.Path, redact(err, s.cfg.APIKey))
		// 502 before any byte: the node may try another host.
		httpjson.ErrorCode(w, http.StatusBadGateway, "server_error", "upstream_unreachable",
			fmt.Sprintf("%s: upstream: %v", s.cfg.Name, redact(err, s.cfg.APIKey)))
		return
	}
	if resp.StatusCode >= 400 {
		s.cfg.Logf("remote %s: %s: upstream HTTP %d after %s", s.cfg.Name, r.URL.Path, resp.StatusCode, time.Since(start).Round(time.Millisecond))
	}
	if s.cfg.Model == s.cfg.Name {
		relay(w, resp)
		return
	}
	relayRenamed(w, resp, s.cfg.Name)
}

// rewriteModel sets the body's "model" and leaves every other key as sent.
func rewriteModel(body []byte, model string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("the request is not a JSON object: %w", err)
	}
	name, _ := json.Marshal(model)
	doc["model"] = name
	return json.Marshal(doc)
}

// relay writes the upstream's status, content type, Retry-After and body,
// flushing each read so a stream stays live.
func relay(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	for _, k := range []string{"Content-Type", "Retry-After"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// relayRenamed is relay with the reply's top-level "model" set to name: in
// a JSON body, and in each `data:` line of an event stream, which is
// rewritten whole and flushed as it ends. Anything that does not parse as a
// JSON object passes through unchanged.
func relayRenamed(w http.ResponseWriter, resp *http.Response, name string) {
	defer resp.Body.Close()
	for _, k := range []string{"Content-Type", "Retry-After"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody))
		if err != nil && len(body) == 0 {
			return
		}
		_, _ = w.Write(renamed(body, name))
		return
	}
	fl, _ := w.(http.Flusher)
	rd := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, rerr := rd.ReadBytes('\n')
		if len(line) > 0 {
			if rest, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				trimmed := bytes.TrimSpace(rest)
				if len(trimmed) > 0 && trimmed[0] == '{' {
					line = append(append([]byte("data: "), renamed(trimmed, name)...), '\n')
				}
			}
			if _, werr := w.Write(line); werr != nil {
				return
			}
			if fl != nil && (len(line) == 1 || line[len(line)-1] == '\n') {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// renamed sets a JSON object's "model" to name if it has one.
func renamed(doc []byte, name string) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(doc, &m) != nil {
		return doc
	}
	if _, ok := m["model"]; !ok {
		return doc
	}
	m["model"], _ = json.Marshal(name)
	out, err := json.Marshal(m)
	if err != nil {
		return doc
	}
	return out
}

// redact keeps the key out of a logged error, in case a transport ever
// quotes a header.
func redact(err error, key string) string {
	msg := err.Error()
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[key]")
	}
	return msg
}
