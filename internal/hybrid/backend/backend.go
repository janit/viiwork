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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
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
	// pins is the sticky table, nil when the rules have no sticky block.
	pins *hybrid.Pins

	// logf writes one routing line to the backend's output, which the node
	// prefixes with the backend's id in its own log. now and after are the
	// busy wait's clock. All three are fixed in tests.
	logf  func(format string, args ...any)
	now   func() time.Time
	after func(time.Duration) <-chan time.Time

	// avail watches the models the rules call, nil when the rules set no
	// availability.fail_after.
	avail *availability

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
	var pins *hybrid.Pins
	if rules.Sticky != nil {
		pins = hybrid.NewPins(rules.Sticky.TTL)
	}
	s := &Server{
		pins:   pins,
		cfg:    cfg,
		rules:  rules,
		caller: hybrid.NewHTTPCaller(cfg.API, nil),
		slots:  make(chan struct{}, cfg.Parallel),
		logf:   log.New(os.Stderr, "", log.LstdFlags).Printf,
		now:    time.Now,
		after:  time.After,
	}
	if rules.FailAfter > 0 {
		// Through the server's fields, so a test that swaps the clock or the
		// log swaps the watcher's too.
		s.avail = newAvailability(cfg.API, rules,
			func() time.Time { return s.now() },
			func(f string, a ...any) { s.logf(f, a...) })
	}
	return s, nil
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

	if s.avail != nil {
		go s.avail.run(ctx)
	}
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

	// The input is the request's last user content; first is the one that
	// opened the conversation, for a step whose input reads .First.
	input := lastUserContent(req.Body)
	first := firstUserContent(req.Body)
	stream := wantsStream(req.Body)
	conv := hybrid.ConversationKey(r.Header, req.Body)

	// A pinned conversation goes straight back to its step: no program run
	// (no gate's latency), and the same model on the same host, whose KV
	// cache already holds every earlier turn. The unless template (an
	// explicit routing keyword) runs the program afresh and re-pins.
	if s.pins != nil && conv != "" && !s.rules.Sticky.Repin(input) {
		if name, ok := s.pins.Get(conv, time.Now()); ok {
			if step := s.rules.StepByName(name); step != nil && step.Passthrough {
				s.logf("conv %s -> %s (%s): pinned", convID(conv), step.Name, step.Model)
				s.forward(w, r, step, req.Body, conv)
				return
			}
		}
	}
	pin := func(res hybrid.Result) {
		s.logf("conv %s -> %s (%s): %s", convID(conv), res.Passthrough.Name, res.Passthrough.Model, s.gateSummary(res))
		if s.pins != nil && conv != "" {
			s.pins.Set(conv, res.Passthrough.Name, time.Now())
		}
	}

	if stream {
		// The generating leg's chunks pass through as they arrive; the
		// answer step's text follows as one closing chunk (the plan: gate
		// and answer steps flush as one chunk), then [DONE]. The SSE header
		// is written with the first chunk, not before the run: a run that
		// fails before any byte answers with a real status (a 429/503 the
		// node retries), and one that ends on a passthrough step relays the
		// forwarded model's own response.
		fl, _ := w.(http.Flusher)
		started := false
		begin := func() {
			if !started {
				started = true
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			}
		}
		sink := sseSink(w, fl)
		res, err := hybrid.Run(r.Context(), s.rules, s.caller, s.cfg.Name, input, hybrid.WithFirst(first),
			hybrid.WithStreamStep(lastChatStep(s.rules), func(chunk []byte) { begin(); sink(chunk) }))
		if err != nil {
			if !started {
				s.writeRunError(w, err)
				return
			}
			sseError(w, fl, err)
			return
		}
		if !started && s.refuseFailedGates(w, res) {
			return
		}
		if res.Passthrough != nil {
			if started {
				// Validation cannot see this (a when decides it): a streamed
				// leg already answered, and a second model cannot follow.
				sseError(w, fl, fmt.Errorf("step %q: a passthrough step cannot follow a streamed chat step", res.Passthrough.Name))
				return
			}
			pin(res)
			s.forward(w, r, res.Passthrough, req.Body, conv)
			return
		}
		begin()
		// The closing chunk is the answer step's text. When the walk ended
		// on a call step the answer IS the streamed leg's text, already
		// sent chunk by chunk — sending it again would double the reply.
		if res.AnswerFromAnswerStep && res.Answer != "" {
			sseContent(w, fl, res.Answer)
		}
		sseDone(w, fl)
		return
	}
	res, err := hybrid.Run(r.Context(), s.rules, s.caller, s.cfg.Name, input, hybrid.WithFirst(first))
	if err != nil {
		s.writeRunError(w, err)
		return
	}
	if s.refuseFailedGates(w, res) {
		return
	}
	if res.Passthrough != nil {
		pin(res)
		s.forward(w, r, res.Passthrough, req.Body, conv)
		return
	}
	chatReply(w, s.cfg.Name, res.Answer)
}

// forward is the passthrough step: the client's own request goes to the
// step's model through the node's API and the reply is relayed as it comes
// — status, content type, Retry-After and body, flushed per read so a
// stream stays live. While the model is busy the step keeps asking for its
// wait, then hands the request to its on_busy step; a refusal that is still
// standing reaches the client's node as this backend's refusal, so the
// node's retry-before-the-first-byte path engages.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, step *hybrid.Step, body []byte, conv string) {
	for {
		if s.refuseFailed(w, step, conv) {
			return
		}
		ctx, cancel := r.Context(), context.CancelFunc(func() {})
		if step.Timeout > 0 {
			// Only an explicit timeout: a generation's length is the
			// client's business, and the default call timeout would cut a
			// long answer.
			ctx, cancel = context.WithTimeout(ctx, step.Timeout)
		}
		resp, err := s.askWhileBusy(ctx, r, step, body, conv)
		if err == nil && refused(resp.StatusCode) && step.OnBusy != "" && r.Context().Err() == nil {
			next := s.rules.StepByName(step.OnBusy)
			s.logf("conv %s: %s (%s) still busy after %s, %s (%s) takes this turn",
				convID(conv), step.Name, step.Model, step.Wait, next.Name, next.Model)
			resp.Body.Close()
			cancel()
			step = next
			continue
		}
		defer cancel()
		if err != nil {
			s.writeRunError(w, err)
			return
		}
		if refused(resp.StatusCode) {
			s.logf("conv %s: %s (%s) refused %d, answering the client with it", convID(conv), step.Name, step.Model, resp.StatusCode)
		}
		relay(w, resp)
		return
	}
}

// askWhileBusy forwards the request and, while the node refuses it as busy
// before any byte, asks again until the step's wait has passed. The wait is
// checked between asks only: a forward the node has admitted is never cut,
// since its model may already be generating the answer.
func (s *Server) askWhileBusy(ctx context.Context, r *http.Request, step *hybrid.Step, body []byte, conv string) (*http.Response, error) {
	deadline := s.now().Add(step.Wait)
	logged := false
	for {
		resp, err := s.caller.Forward(ctx, step.Model, body, r.Header, step.StripWords, conv)
		if err != nil || !refused(resp.StatusCode) || step.Wait <= 0 {
			return resp, err
		}
		left := deadline.Sub(s.now())
		if left <= 0 {
			return resp, nil
		}
		if !logged {
			logged = true
			s.logf("conv %s: %s (%s) busy (%d), waiting up to %s", convID(conv), step.Name, step.Model, resp.StatusCode, step.Wait)
		}
		delay := retryDelay(resp.Header.Get("Retry-After"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if delay > left {
			delay = left
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.after(delay):
		}
	}
}

// refused is a status the node answers when every slot that could take the
// request is full (429) or nothing could take it now (503): the busy case,
// as opposed to an answer or a fault.
func refused(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable
}

// retryDelay is the pause between asks: the refusal's Retry-After, held
// between one and five seconds. The node's own queue does most of the
// waiting (each ask queues for routing.queue_timeout before it is refused),
// so the pause only keeps a refusal that comes back at once from spinning.
func retryDelay(retryAfter string) time.Duration {
	d := 2 * time.Second
	if n, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil {
		d = time.Duration(n) * time.Second
	}
	return min(max(d, time.Second), 5*time.Second)
}

// relay writes a forwarded response to the client: status, content type,
// Retry-After and body, flushed per read so a stream stays live.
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
				return // the client is gone; the deferred close ends the leg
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

// refuseFailed answers 500 when the step's model has been unavailable for
// the rules' fail_after: the request is refused, naming the model, rather
// than served by whatever an alias falls back to.
func (s *Server) refuseFailed(w http.ResponseWriter, step *hybrid.Step, conv string) bool {
	why, failed := s.avail.failed(step.Model)
	if !failed {
		return false
	}
	msg := fmt.Sprintf("%s: step %s needs %s; refusing rather than falling back", s.cfg.Name, step.Name, why)
	s.logf("conv %s: %s", convID(conv), msg)
	httpjson.ErrorCode(w, http.StatusInternalServerError, errTypeServer, "model_unavailable", msg)
	return true
}

// refuseFailedGates answers 500 when a call step of the run failed (it was
// timed but left no result, so an on_error or on_timeout jump went on
// without it) and its model has been unavailable for fail_after: a dead
// gate would otherwise send every request down its error path unnoticed.
func (s *Server) refuseFailedGates(w http.ResponseWriter, res hybrid.Result) bool {
	if s.avail == nil {
		return false
	}
	for _, t := range res.Timings {
		if _, ok := res.Steps[t.Name]; ok {
			continue
		}
		if step := s.rules.StepByName(t.Name); step != nil && s.refuseFailed(w, step, "") {
			return true
		}
	}
	return false
}

// convID is a conversation's name in the log: a short hash, so a client's
// session header never lands in a log file, and "-" for a request with no
// conversation.
func convID(conv string) string {
	if conv == "" {
		return "-"
	}
	sum := sha256.Sum256([]byte(conv))
	return hex.EncodeToString(sum[:4])
}

// gateSummary is why a run ended on its passthrough step: the verdict of
// every systemone gate that was asked, in rules order ("error" for one that
// failed), or that none was asked (a keyword or a when chose the step).
func (s *Server) gateSummary(res hybrid.Result) string {
	var parts []string
	for _, st := range s.rules.Steps {
		if !st.SystemOne {
			continue
		}
		if r, ok := res.Steps[st.Name]; ok {
			if c, ok := r["choice"].(string); ok && c != "" {
				p, _ := r["p"].(float64)
				parts = append(parts, fmt.Sprintf("%s=%s(%.2f)", st.Name, c, p))
				continue
			}
			parts = append(parts, fmt.Sprintf("%s=%v", st.Name, r["verdict"]))
			continue
		}
		// Timed but no result: the gate was asked and failed, and an
		// on_error or on_timeout jump went on without its verdict.
		for _, t := range res.Timings {
			if t.Name == st.Name {
				parts = append(parts, st.Name+"=error")
				break
			}
		}
	}
	if len(parts) == 0 {
		return "no gate asked"
	}
	return strings.Join(parts, " ")
}

// lastUserContent is the text of the request's last user message: the
// program's {{ .Input }}. Content is a string or an array of parts (OpenAI's
// multimodal shape, and what the Messages dialect's translation produces);
// the text parts are joined and every other part is ignored.
// firstUserContent is the text of the request's first user message.
func firstUserContent(body []byte) string {
	var doc struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	for _, m := range doc.Messages {
		if m.Role == "user" {
			return contentText(m.Content)
		}
	}
	return ""
}

func lastUserContent(body []byte) string {
	var doc struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	for i := len(doc.Messages) - 1; i >= 0; i-- {
		if doc.Messages[i].Role == "user" {
			return contentText(doc.Messages[i].Content)
		}
	}
	return ""
}

func contentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range parts {
		if p.Type != "text" || p.Text == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(p.Text)
	}
	return sb.String()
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
		if s.IsCall() && !s.SystemOne && !s.Passthrough {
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
