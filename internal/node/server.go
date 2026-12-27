package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/activity"
	"github.com/janit/viiwork/v2/internal/api"
	"github.com/janit/viiwork/v2/internal/catalog"
	"github.com/janit/viiwork/v2/internal/gpu"
	"github.com/janit/viiwork/v2/internal/httpjson"
	"github.com/janit/viiwork/v2/internal/modelinfo"
	"github.com/janit/viiwork/v2/internal/power"
	"github.com/janit/viiwork/v2/mesh"
	"github.com/janit/viiwork/v2/mesh/meshclient"
	"github.com/janit/viiwork/v2/meshapi"
	"github.com/janit/viiwork/v2/web"
)

// maxPromptResponseBytes caps a proxied member prompt response. The store
// truncates prompts well below this, so the slack only covers JSON overhead.
const maxPromptResponseBytes = 1 << 20

// promptClient is /v1/mesh/prompt's outbound client: the dial and the whole
// request are bounded, so a member that accepts the connection but never
// answers cannot pin a handler goroutine (as v1).
var promptClient = meshclient.New(meshclient.Options{DialTimeout: 5 * time.Second, Timeout: 30 * time.Second})

type ServerDeps struct {
	Self           string
	Version        string
	Started        time.Time
	StreamCtx      context.Context // cancelled at shutdown; ends every SSE handler
	Inference      http.Handler    // *proxy.Handler
	Aliases        http.Handler    // alias.NewHandler
	AliasInfo      func() meshapi.AliasesResponse
	Status         func() meshapi.NodeStatus
	Cluster        func() meshapi.ClusterResponse
	Members        func() []mesh.Member
	Activity       *activity.Log
	GPUHistory     *gpu.History
	GPUBroadcaster *gpu.Broadcaster
	GPUAvailable   func() bool
	PowerControl   *power.Controller // nil = power endpoints answer 503
	CORS           *CORS             // nil = no CORS headers
	Catalog        http.Handler      // *catalog.Handler; nil = /api.json is 404
	ModelInfo      http.Handler      // *modelinfo.Handler; nil = /v1/model/info is 404
	Health         func() (healthy, total int, models int)
	Update         http.Handler // /v1/update; nil = 404
	Park           http.Handler // /v1/models/down and /up; nil = 404
	KVShare        http.Handler // /v1/kvshare/*: members only; nil = 404
}

type server struct {
	d ServerDeps
}

// NewServer is the node's one HTTP API: inference, aliases, status, the
// dashboards and their streams.
func NewServer(d ServerDeps) http.Handler {
	if d.StreamCtx == nil {
		d.StreamCtx = context.Background()
	}
	return &server{d: d}
}

// wroteWriter records whether a handler has started its response, so a
// recovered panic knows whether a 500 can still be sent. It keeps Flusher —
// every stream asserts it — and Unwrap for http.ResponseController.
type wroteWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *wroteWriter) WriteHeader(code int) {
	if code >= 200 { // a 1xx informational header does not commit the response
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *wroteWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *wroteWriter) Flush() {
	w.wrote = true // flushing commits the header
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *wroteWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// recoverPanic turns a handler panic into the least wrong response. An
// http.ErrAbortHandler is net/http's own "abort this response" signal — the
// proxy raises it on a truncated stream — so it is re-raised untouched and
// unlogged. Any other panic is logged; if nothing was written yet the client
// gets a 500, and otherwise the response is already a 200 with part of a body,
// so the only honest thing left is to abort the connection rather than append
// an error message to it.
func recoverPanic(w *wroteWriter, r *http.Request) {
	rv := recover()
	if rv == nil {
		return
	}
	if err, ok := rv.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(rv)
	}
	buf := make([]byte, 4096)
	n := runtime.Stack(buf, false)
	log.Printf("[PANIC] %s %s: %v\n%s", r.Method, r.URL.Path, rv, buf[:n])
	if w.wrote {
		panic(http.ErrAbortHandler)
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

// inferencePath reports whether path belongs to the inference handler: its
// discovery endpoints, or any path a client API dialect registered (C8), so a
// new dialect is served without an edit here.
func inferencePath(path string) bool {
	switch path {
	case meshapi.PathModels, meshapi.PathCapacity, meshapi.PathFleetCapacity, meshapi.PathSystemOne:
		return true
	}
	_, ok := api.Lookup(path)
	return ok
}

func (s *server) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w := &wroteWriter{ResponseWriter: rw}
	defer recoverPanic(w, r)

	// CORS runs before routing for two reasons: the allow header has to land on
	// every response including the SSE streams and the error paths, and a
	// preflight has to be answered here or not at all, since the routes below
	// match only GET and POST.
	if s.d.CORS != nil && s.d.CORS.apply(w, r) {
		return
	}
	// So does the CSRF guard (cors.go): a refused write must never reach a
	// handler. It runs with or without CORS configured — a nil CORS refuses
	// every foreign origin.
	if s.d.CORS.guardWrite(w, r) {
		return
	}

	path, get := r.URL.Path, r.Method == http.MethodGet
	switch {
	case path == meshapi.PathHealth && get:
		s.handleHealth(w)
	case path == meshapi.PathModelsDown || path == meshapi.PathModelsUp:
		if s.d.Park == nil {
			http.NotFound(w, r)
			return
		}
		s.d.Park.ServeHTTP(w, r)
	case inferencePath(path):
		s.d.Inference.ServeHTTP(w, r)
	case path == catalog.Path && get && s.d.Catalog != nil:
		// Not a /v1 endpoint: the path is OpenCode's to choose, since it
		// appends /api.json to whatever URL it is pointed at.
		s.d.Catalog.ServeHTTP(w, r)
	case path == modelinfo.Path && get && s.d.ModelInfo != nil:
		// LiteLLM's path, and LiteLLM's document — but only the document.
		// Inference stays on the OpenAI-compatible endpoints above, which is
		// the transport these clients speak anyway: a node must never
		// advertise a dialect it will not then accept requests in.
		s.d.ModelInfo.ServeHTTP(w, r)
	case path == meshapi.PathAliases || strings.HasPrefix(path, meshapi.PathAliases+"/"):
		s.d.Aliases.ServeHTTP(w, r)
	case path == meshapi.PathStatus && get:
		writeJSON(w, s.d.Status())
	case path == meshapi.PathCluster && get:
		writeJSON(w, s.d.Cluster())
	case path == "/" && get:
		writePage(w, web.DashboardHTML)
	case path == "/mesh" && get:
		writePage(w, web.MeshHTML)
	case path == "/chat" && get:
		writePage(w, web.ChatHTML)
	case path == "/prompt" && get:
		// A full page rather than a modal: each row is a real link, so a batch
		// can be opened in background tabs and read side by side.
		writePage(w, web.PromptHTML)
	case path == "/v1/metrics" && get:
		s.handleMetrics(w)
	case path == "/v1/metrics/stream" && get:
		s.handleMetricsStream(w, r)
	case path == meshapi.PathActivity && get:
		s.handleActivity(w)
	case path == meshapi.PathActivityStream && get:
		s.handleActivityStream(w, r)
	case path == meshapi.PathPrompts && get:
		s.handlePromptLookup(w, r)
	case path == meshapi.PathMeshPrompt && get:
		s.handleMeshPrompt(w, r)
	case path == meshapi.PathMeshStream && get:
		s.handleMeshStream(w, r)
	case path == meshapi.PathPower && r.Method == http.MethodPost:
		s.handlePower(w, r)
	case path == meshapi.PathMeshPower && r.Method == http.MethodPost:
		s.handleMeshPower(w, r)
	case path == meshapi.PathKVShareManifest || path == meshapi.PathKVSharePut:
		// Not inference and not a dialect path: members move session
		// replicas here, authorised like a forward (internal/sessionshare).
		if s.d.KVShare == nil {
			http.NotFound(w, r)
			return
		}
		s.d.KVShare.ServeHTTP(w, r)
	case path == meshapi.PathUpdate || strings.HasPrefix(path, meshapi.PathUpdate+"/"):
		if s.d.Update == nil {
			http.NotFound(w, r)
			return
		}
		s.d.Update.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	httpjson.Write(w, http.StatusOK, v)
}

func writePage(w http.ResponseWriter, page []byte) {
	w.Header().Set("Content-Type", "text/html")
	w.Write(page)
}

// handleHealth answers 503 only when models are configured and not one
// backend is healthy (P6 Decision 5): a node with no models is a router, and
// healthy.
func (s *server) handleHealth(w http.ResponseWriter) {
	healthy, total, models := 0, 0, 0
	if s.d.Health != nil {
		healthy, total, models = s.d.Health()
	}
	resp := map[string]any{
		"status":           "ok",
		"version":          s.d.Version,
		"node":             s.d.Self,
		"uptime_seconds":   int(time.Since(s.d.Started).Seconds()),
		"backends_healthy": healthy,
		"backends_total":   total,
	}
	code := http.StatusOK
	if models > 0 && healthy == 0 {
		resp["status"] = "unhealthy"
		code = http.StatusServiceUnavailable
	}
	httpjson.Write(w, code, resp)
}

func (s *server) handleMetrics(w http.ResponseWriter) {
	if s.d.GPUHistory == nil || s.d.GPUAvailable == nil || !s.d.GPUAvailable() {
		writeJSON(w, map[string]any{"available": false})
		return
	}
	all := s.d.GPUHistory.AllGPUSamples()
	gpus := make(map[string][]gpu.GPUSample, len(all))
	for id, samples := range all {
		gpus[strconv.Itoa(id)] = samples
	}
	writeJSON(w, map[string]any{
		"available":        true,
		"interval_seconds": 5,
		"max_samples":      720,
		"gpus":             gpus,
	})
}

func (s *server) handleMetricsStream(w http.ResponseWriter, r *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	if s.d.GPUBroadcaster == nil {
		http.Error(w, "metrics not available", http.StatusServiceUnavailable)
		return
	}
	sseHeaders(w)

	ch := s.d.GPUBroadcaster.Subscribe()
	defer s.d.GPUBroadcaster.Unsubscribe(ch)
	// Send the headers now: a node without telemetry may never publish a
	// sample, and an EventSource waits on the headers to open.
	w.WriteHeader(http.StatusOK)
	f.Flush()

	s.pumpSSE(w, r, f, ch)
}

// sseHeaders sets the response headers every event stream starts with.
func sseHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
}

// pumpSSE writes each frame from ch as a data event, until the client leaves,
// the node shuts down or ch is closed.
func (s *server) pumpSSE(w http.ResponseWriter, r *http.Request, f http.Flusher, ch <-chan []byte) {
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.d.StreamCtx.Done():
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", data)
			f.Flush()
		}
	}
}

func (s *server) handleActivity(w http.ResponseWriter) {
	if s.d.Activity == nil {
		writeJSON(w, map[string]any{"events": []struct{}{}})
		return
	}
	writeJSON(w, map[string]any{"events": s.d.Activity.Recent()})
}

func (s *server) handleActivityStream(w http.ResponseWriter, r *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	if s.d.Activity == nil {
		http.Error(w, "activity log not available", http.StatusServiceUnavailable)
		return
	}
	sseHeaders(w)

	// Subscribe before reading the backlog, never after: an event landing
	// between the two would otherwise fall in the gap and be delivered by
	// neither. The overlap this creates instead — an event in both the backlog
	// and the live feed — is the safe direction, and consumers deduplicate.
	ch := s.d.Activity.Subscribe()
	defer s.d.Activity.Unsubscribe(ch)

	for _, ev := range s.d.Activity.Backlog() {
		b, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	f.Flush()

	s.pumpSSE(w, r, f, ch)
}

// handlePromptLookup serves this node's own stored prompt for a request id.
// It is also what handleMeshPrompt proxies to on the member that actually owns
// a given rid — request ids are a per-process counter, not cluster-wide, so a
// lookup only ever makes sense against the node that minted it.
func (s *server) handlePromptLookup(w http.ResponseWriter, r *http.Request) {
	rid, err := strconv.ParseInt(r.URL.Query().Get("rid"), 10, 64)
	if err != nil || s.d.Activity == nil {
		http.NotFound(w, r)
		return
	}
	entry, ok := s.d.Activity.GetPrompt(rid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, entry)
}

// handleMeshPrompt is the fan-out entry point the mesh dashboard's prompt page
// calls. An empty addr means the request originated on whichever node the
// browser's /v1/mesh/stream connection landed on (mirroring how the mesh
// stream leaves MeshEvent.Addr unset for its own local events), so it is served
// from this node's own store. A non-empty addr names a member, and the browser
// may not be able to reach it directly, so this proxies server-side instead,
// the same reasoning as the rest of the mesh fan-out.
func (s *server) handleMeshPrompt(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("addr")
	if addr == "" {
		s.handlePromptLookup(w, r)
		return
	}
	// addr is attacker-controllable: it arrives as a query parameter, and this
	// handler fetches it and echoes the response back. Forwarding it verbatim
	// would turn any node into an SSRF probe for its own network — the mesh is
	// on a LAN alongside IPMI and management interfaces. Only alive members'
	// API addresses are allowed (P6 Decision 9); the dashboard never needs any
	// other.
	if !s.isMemberAddr(addr) {
		http.Error(w, `{"error":{"message":"unknown peer","type":"invalid_request"}}`, http.StatusBadRequest)
		return
	}
	// Re-serialise rid from the parsed integer rather than passing the raw
	// string through, so nothing can smuggle extra query parameters or path
	// segments into the member request.
	rid, err := strconv.ParseInt(r.URL.Query().Get("rid"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	url := "http://" + addr + meshapi.PathPrompts + "?rid=" + strconv.FormatInt(rid, 10)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
	if err != nil {
		http.Error(w, `{"error":{"message":"bad peer address","type":"invalid_request"}}`, http.StatusBadRequest)
		return
	}
	resp, err := promptClient.Do(req)
	if err != nil {
		http.Error(w, `{"error":{"message":"peer unreachable","type":"server_error"}}`, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	// Bound the copy: the body is a prompt entry from a member, and a member
	// that is compromised or simply wrong should not be able to stream
	// unbounded data through this node into the browser.
	io.Copy(w, io.LimitReader(resp.Body, maxPromptResponseBytes))
}

// isMemberAddr reports whether addr is an alive member's API address. Matching
// is exact: resolving or normalising here would reintroduce the SSRF this
// guards against.
func (s *server) isMemberAddr(addr string) bool {
	if s.d.Members == nil {
		return false
	}
	for _, m := range s.d.Members() {
		if m.State == meshapi.MemberAlive && m.APIAddr() == addr {
			return true
		}
	}
	return false
}
