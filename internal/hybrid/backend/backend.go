// Package backend is the hybrid engine's launchable backend: the
// `viiwork hybrid-backend` subcommand. It is a small Go process with no
// weights that answers one model's chat completions by running that model's
// rule program — a group of real mesh endpoints plus the operator's rules —
// and returning one OpenAI-shaped reply.
//
// It binds 127.0.0.1 only (the node assigns the port and probes /health),
// answers to exactly one model name, and refuses a request naming any other
// (400). A request that finds no free slot is refused 429 at once, never
// queued inside the backend: the node's routing treats that like any
// backend's refusal and retries before the first byte.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/janit/viiwork/v2/internal/api"
	_ "github.com/janit/viiwork/v2/internal/api/anthropic" // the Messages dialect rides along
	"github.com/janit/viiwork/v2/internal/httpjson"
	"github.com/janit/viiwork/v2/internal/hybrid"
	_ "github.com/janit/viiwork/v2/internal/proxy" // the native OpenAI dialect registers itself from its package
	"github.com/janit/viiwork/v2/meshapi"
)

// Error types the backend writes, spelled as the node's handler spells them
// (meshapi carries rate_limit and unavailable; the rest are the handler's).
const (
	errTypeInvalidRequest = "invalid_request"
	errTypeServer         = "server_error"
)

// maxRequestBody bounds one request: a prompt can be large, a model file
// cannot arrive here.
const maxRequestBody = 64 << 20

// Config is what the subcommand's flags carry.
type Config struct {
	// Rules is the model's rules file (models[].path).
	Rules string
	// Name is the model id this backend answers to.
	Name string
	// Parallel is the slot count: concurrent judgements.
	Parallel int
	// API is the node's base URL the legs call (http://127.0.0.1:8086).
	API string
	// Listen is the bind address; it must be 127.0.0.1 with a port.
	Listen string
}

// Server is one hybrid backend.
type Server struct {
	cfg    Config
	rules  *hybrid.Rules
	caller *hybrid.HTTPCaller

	slots chan struct{}

	mu     sync.Mutex
	server *http.Server
	ln     net.Listener
	addr   string
}

// New validates the rules and builds the server. The rules are loaded with
// the model's own name as the loop guard's self: bad rules refuse the backend
// before it listens, the strata discipline.
func New(cfg Config) (*Server, error) {
	if cfg.Parallel < 1 {
		return nil, fmt.Errorf("--parallel must be >= 1")
	}
	if cfg.Listen == "" {
		// The Handler-only shape (tests, and any embedder): nothing binds
		// until Run, so there is nothing to check yet.
		cfg.Listen = "127.0.0.1:0"
	}
	if err := checkListen(cfg.Listen); err != nil {
		return nil, err
	}
	if cfg.API == "" {
		return nil, fmt.Errorf("--api is required: the legs call the node's API")
	}
	rules, err := hybrid.Load(cfg.Rules)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Rules, err)
	}
	if err := rules.Validate(cfg.Name); err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Rules, err)
	}
	return &Server{
		cfg:    cfg,
		rules:  rules,
		caller: hybrid.NewHTTPCaller(cfg.API, nil),
		slots:  make(chan struct{}, cfg.Parallel),
	}, nil
}

// checkListen enforces the loopback-only bind: a backend on a routable
// interface is an unauthenticated inference server on the tailnet (Spec's
// own rule, engine.go).
func checkListen(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("hybrid-backend: --listen %q: %w", listen, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("hybrid-backend: --listen %q: the port must be a number", listen)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() || ip.IsUnspecified() {
		return fmt.Errorf("hybrid-backend: --listen %q must bind 127.0.0.1 (a backend on a routable interface is an unauthenticated inference server on the tailnet)", listen)
	}
	return nil
}

// Addr is the address the server listens on, once Run has bound it.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Run serves until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// No write timeout: a streamed judge leg is a live response.
	}
	s.mu.Lock()
	s.server, s.ln, s.addr = srv, ln, ln.Addr().String()
	s.mu.Unlock()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Handler is the backend's HTTP surface: /health and the inference paths of
// every registered dialect, so the Messages API rides along without the
// backend knowing about it.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST "+meshapi.PathChatCompletions, s.handleChat)
	// Every other registered dialect path (the Messages API) goes through
	// the same decode-and-translate path the node's route table uses.
	for _, path := range knownDialectPaths {
		if path == meshapi.PathChatCompletions {
			continue // the native handler above
		}
		mux.HandleFunc("POST "+path, s.handleDialect(path))
	}
	return mux
}

// knownDialectPaths is the registry's paths, read at init of the backend
// package: the seam the node's route table uses, reused so a dialect never
// needs an edit here (the node's own rule).
var knownDialectPaths = []string{meshapi.PathChatCompletions, "/v1/messages"}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	httpjson.Write(w, http.StatusOK, map[string]any{"status": "ok", "model": s.cfg.Name})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	s.serveInference(w, r, meshapi.PathChatCompletions)
}

func (s *Server) handleDialect(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.serveInference(w, r, path) }
}

// serveInference is the whole request path: decode through the dialect
// registry, check the model name, take a slot, run the program, and write
// the reply — OpenAI-shaped for a chat client, translated by the dialect's
// wrapper for one that expects another shape.
func (s *Server) serveInference(w http.ResponseWriter, r *http.Request, path string) {
	d, ok := api.Lookup(path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A dialect with its own reply shape wraps the client's writer before
	// anything is written, exactly as the node's handler does: every reply
	// below reaches the client translated.
	if rw, ok := d.(api.ResponseWrapper); ok {
		tw := rw.WrapResponse(w)
		defer tw.Finish()
		w = tw
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, "failed to read request")
		return
	}
	req, _, err := d.Decode(r, body)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, "request body is not a valid "+d.Name()+" request")
		return
	}
	if req.Model != s.cfg.Name {
		httpjson.ErrorCode(w, http.StatusBadRequest, errTypeInvalidRequest, "model",
			fmt.Sprintf("this backend serves %q, not %q", s.cfg.Name, req.Model))
		return
	}
	// The slot: refused at once when full, never queued inside the backend.
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.Header().Set("Retry-After", "5")
		httpjson.Error(w, http.StatusTooManyRequests, meshapi.ErrTypeRateLimit, "no free slot")
		return
	}

	// The input is the request's last user content.
	input := lastUserContent(req.Body)
	stream := wantsStream(req.Body)

	if stream {
		// The generating leg's chunks pass through as they arrive; the
		// answer step's text follows as one closing chunk (the plan: gate
		// and answer steps flush as one chunk), then [DONE].
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		res, err := hybrid.Run(r.Context(), s.rules, s.caller, s.cfg.Name, input,
			hybrid.WithStreamStep(lastChatStep(s.rules), sseSink(w, fl)))
		if err != nil {
			sseError(w, fl, err)
			return
		}
		// The closing chunk is the answer step's text. When the walk ended
		// on a call step the answer IS the streamed leg's text, already
		// sent chunk by chunk — sending it again would double the reply.
		if res.AnswerFromAnswerStep && res.Answer != "" {
			sseContent(w, fl, res.Answer)
		}
		sseDone(w, fl)
		return
	}
	res, err := hybrid.Run(r.Context(), s.rules, s.caller, s.cfg.Name, input)
	if err != nil {
		s.writeRunError(w, err)
		return
	}
	chatReply(w, s.cfg.Name, res.Answer)
}

// lastUserContent is the text of the request's last user message: the
// program's {{ .Input }}.
func lastUserContent(body []byte) string {
	var doc struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	for i := len(doc.Messages) - 1; i >= 0; i-- {
		if doc.Messages[i].Role == "user" {
			return doc.Messages[i].Content
		}
	}
	return ""
}

// wantsStream reports whether the request asked for a streamed reply.
func wantsStream(body []byte) bool {
	var doc struct {
		Stream bool `json:"stream"`
	}
	return json.Unmarshal(body, &doc) == nil && doc.Stream
}

// lastChatStep is the step whose reply streams: the last call step with a
// chat prompt (the judge leg — the only generating one).
func lastChatStep(rules *hybrid.Rules) string {
	name := ""
	for _, s := range rules.Steps {
		if s.IsCall() && !s.SystemOne {
			name = s.Name
		}
	}
	return name
}

// sseSink writes one chunk of the generating leg as an SSE delta, flushing
// as it goes (the node flushes per chunk; buffering here would show the
// client nothing until the end).
func sseSink(w http.ResponseWriter, fl http.Flusher) func(chunk []byte) {
	return func(chunk []byte) {
		var text string
		if err := json.Unmarshal(chunk, &text); err == nil {
			chunk, _ = json.Marshal(text)
		}
		ev := map[string]any{
			"choices": []any{map[string]any{"delta": map[string]string{"content": string(chunk)}}},
		}
		b, _ := json.Marshal(ev)
		_, _ = w.Write(append(append([]byte("data: "), b...), '\n', '\n'))
		if fl != nil {
			fl.Flush()
		}
	}
}

// sseContent writes one whole chunk as a delta (the answer step's text:
// gate and answer steps flush as one chunk, the plan's rule).
func sseContent(w http.ResponseWriter, fl http.Flusher, text string) {
	sseSink(w, fl)([]byte(text))
}

func sseDone(w http.ResponseWriter, fl http.Flusher) {
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

// writeRunError answers a failed run. A leg that the node's API refused
// (429/503 — the mesh busy) is answered as the client's own refusal with
// Retry-After, so the node's retry-before-the-first-byte path engages; any
// other failure is a 502.
func (s *Server) writeRunError(w http.ResponseWriter, err error) {
	var se *hybrid.StatusError
	if errors.As(err, &se) && (se.Status == http.StatusTooManyRequests || se.Status == http.StatusServiceUnavailable) {
		w.Header().Set("Retry-After", "5")
		if se.Status == http.StatusTooManyRequests {
			httpjson.Error(w, se.Status, meshapi.ErrTypeRateLimit, err.Error())
		} else {
			httpjson.Error(w, se.Status, meshapi.ErrTypeUnavailable, err.Error())
		}
		return
	}
	httpjson.Error(w, http.StatusBadGateway, errTypeServer, err.Error())
}

func sseError(w http.ResponseWriter, fl http.Flusher, err error) {
	ev, _ := json.Marshal(map[string]any{"error": map[string]string{"message": err.Error()}})
	_, _ = w.Write(append(append([]byte("event: error\ndata: "), ev...), '\n', '\n'))
	if fl != nil {
		fl.Flush()
	}
}

// chatReply writes the OpenAI-shaped completion of one answer.
func chatReply(w http.ResponseWriter, model, answer string) {
	resp := map[string]any{
		"id":      "chatcmpl-hybrid",
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": answer},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	}
	httpjson.Write(w, http.StatusOK, resp)
}
