package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/janit/viiwork/v2/internal/activity"
	"github.com/janit/viiwork/v2/internal/httpjson"
	"github.com/janit/viiwork/v2/internal/route"
	"github.com/janit/viiwork/v2/meshapi"
)

// systemone.go is the decision-model surface (v2.16): POST /v1/systemone,
// answered by a model whose published modality is "decision".
//
// It is deliberately NOT a C8 dialect. A dialect's contract is that
// everything past decode is OpenAI — but there is nothing to translate:
// llama.cpp's decision endpoint answers a shape of its own, and a
// decision-only checkpoint refuses text generation outright, so a question
// cannot become a chat completion and back. The request therefore travels
// the mesh exactly as it arrived, and the router's job is the same one v2.13
// learned with viiwork-voice: keep the request and the model's kind together
// (route.Request.Decision), which refuses it up front when they do not
// belong. The dispatch loop, the lease rules, the refusal marks, the queue,
// the activity events and the counters are all the chat path's, reused as
// they are — a question occupies a slot, is admitted strictly as a forward,
// and is billed like any other request.

// systemOneImageMarkers are the byte scans that decide whether a question
// carries media: the data-URL spellings of the files/images/audio fields and
// of image_url parts inside a chat-shaped state. A false negative only loses
// the image-class preference (the backend answers 501, honestly); a false
// positive asks for a host that reads images, which is never wrong about
// whether the model can — it only narrows the pool.
var systemOneImageMarkers = [][]byte{
	[]byte(`"data:image/`),
	[]byte(`"data:audio/`),
	[]byte(`"image_url"`),
}

// systemOneRequest is the whole of what routing reads from a question. The
// body itself travels to the engine untouched: state and questions are the
// model's business, not the node's.
type systemOneRequest struct {
	Model string          `json:"model"`
	State json.RawMessage `json:"state"`
	// Questions presence is not checked here: a malformed or empty request
	// is answered 400 by the engine, which knows what a valid question is
	// and has the prompt to prove it. The node has no opinion worth the
	// decode cost on the hot path.
}

func decodeSystemOne(body []byte) (systemOneRequest, error) {
	var r systemOneRequest
	if err := json.Unmarshal(body, &r); err != nil {
		return r, err
	}
	return r, nil
}

func systemOneHasImage(body []byte) bool {
	for _, m := range systemOneImageMarkers {
		if bytes.Contains(body, m) {
			return true
		}
	}
	return false
}

// systemOnePromptText is what the prompt history shows for a question: the
// state the client asked about. A state that does not decode as JSON (a body
// with the field absent) shows nothing rather than the whole request: the
// answers, recorded as the output, only make sense next to the state.
func systemOnePromptText(body []byte) string {
	var r systemOneRequest
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	return string(r.State)
}

// resolveSystemOne resolves the requested name the way a decision request
// must: an alias is allowed to target a decision model, which the text
// resolver's OtherModalityOnly rule would refuse out of hand — for this
// request that target is exactly what is wanted.
func (h *Handler) resolveSystemOne(requested string) (model, alias string, err error) {
	if h.d.ResolveDecision != nil {
		return h.d.ResolveDecision(requested)
	}
	if h.d.Resolve != nil {
		return h.d.Resolve(requested)
	}
	return requested, "", nil
}

// handleSystemOne runs the decision flow: parse, verify a forward, resolve,
// then the shared dispatch loop with Decision set, which is where every
// modality rule lives.
func (h *Handler) handleSystemOne(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	body, err := readBodyPresized(r.Body, r.ContentLength)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpjson.Error(w, http.StatusRequestEntityTooLarge, errTypeInvalidRequest, "request body too large")
			return
		}
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, "failed to read request")
		return
	}
	req, err := decodeSystemOne(body)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, "request body is not a JSON object")
		return
	}
	if req.Model == "" {
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, "model is required")
		return
	}
	taskID := ""
	if r.URL.RawQuery != "" {
		taskID = r.URL.Query().Get("task")
	}
	taskID = sanitizeTaskID(firstNonEmpty(taskID, r.Header.Get(HeaderTask)))

	_, forwarded := h.d.Auth.Verify(r, body)
	label := r.Header.Get(meshapi.HeaderClient)
	stripMeshHeaders(r.Header)
	client := h.clientOf(r, forwarded, label)

	// A forward carries the real name, resolved once on the origin.
	model, alias := req.Model, ""
	if !forwarded {
		m, a, err := h.resolveSystemOne(req.Model)
		if err != nil {
			var re *ResolveError
			if errors.As(err, &re) {
				if re.RetryAfter > 0 {
					w.Header().Set("Retry-After", strconv.Itoa(re.RetryAfter))
				}
				httpjson.Error(w, re.Status, re.Type, re.Message)
				return
			}
			log.Printf("proxy: resolving decision model %q: %v", req.Model, err)
			httpjson.Error(w, http.StatusInternalServerError, errTypeServer, "model resolution failed")
			return
		}
		model, alias = m, a
		if alias != "" {
			// Engines and peers see the name they serve; a receiver never
			// resolves. Only aliased questions pay for the rewrite.
			body = rewriteModel(body, model)
		}
	}

	host, prefer, bad := h.hostAndPrefer(r, forwarded)
	if bad != "" {
		httpjson.Error(w, http.StatusBadRequest, errTypeInvalidRequest, bad)
		return
	}

	w, capture := newCaptureWriter(w)
	d := &dispatch{
		model: model, alias: alias, host: host, prefer: prefer, taskID: taskID, body: body,
		forwarded: forwarded,
		// A question has no thinking to rewrite, no usage to ask for and no
		// session to keep warm: it is one batch and one document.
		thinkDisabled: false,
		decision:      true,
		client:        client,
		images:        !forwarded && systemOneHasImage(body),
		record:        !forwarded && h.d.Activity != nil, start: start, capture: capture,
	}
	if d.record {
		// The prompt history names both the model and the alias it was asked
		// for, as a chat turn does; the answer JSON is the output.
		historyModel := model
		if alias != "" {
			historyModel = model + " (alias " + alias + ")"
		}
		d.rid = activity.NewRequestID()
		h.d.Activity.StorePrompt(d.rid, historyModel, systemOnePromptText(body))
		defer func() {
			recordReply(h.d.Activity, d.rid, historyModel, systemOneOutput(capture), time.Since(start), d.outTokens, d.genMS)
		}()
	}
	h.dispatch(w, r, d)
}

// systemOneOutput is the history's output for a question: the answer
// document itself, verbatim. captureWriter.Output parses assistant text out
// of an OpenAI reply — a decision answer has none, and rendering the
// document is the dashboard's job, not the capture's. A failed answer
// records the error body, as a failed chat turn does.
func systemOneOutput(c *captureWriter) string {
	if c == nil {
		return ""
	}
	out := strings.TrimSpace(string(c.buf))
	if c.overflow {
		out += "\n\n... [output truncated: response exceeded the capture limit]"
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// decisionHint completes the 400 for a modality refusal so the client hears
// where its request does belong.
func decisionHint(me *route.ModalityError) string {
	switch me.Modality {
	case meshapi.ModalityDecision:
		return " — ask it typed questions with POST " + meshapi.PathSystemOne
	case meshapi.ModalityText:
		return " — it generates text; a decision model answers " + meshapi.PathSystemOne + " questions"
	}
	return ""
}
