package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/internal/api"
	"github.com/janit/viiwork/v2/internal/route"
	"github.com/janit/viiwork/v2/meshapi"
)

// systemOneAnswer is the shape a llama.cpp decision endpoint answers with:
// one JSON document keyed by question id, no stream, and output_tokens
// pinned at zero because a question is one batch (condensed from the real
// clef-flash capture in internal/engine/systemone/testdata).
const systemOneAnswer = `{"model":"clef-flash","answers":{"billing":{"type":"choice","choice":"invoice",` +
	`"probabilities":{"invoice":0.977,"quote":0.023},"confidence":0.965},` +
	`"urgency":{"type":"score","score":2.21,"confidence":0.21}},"usage":{"input_tokens":324,"output_tokens":0}}`

const systemOneReq = `{"model":"clef","state":{"invoice":"due 2026-12-01","sender":"ACME"},"questions":[{"kind":"choice","task":"billing","options":["invoice","quote"]}]}`

// decisionFx is a node that runs the text model "m" and the decision model
// "clef" itself, with "gb2" running clef too. The local engine records the
// path and body it was sent.
func decisionFx(t *testing.T) (*handlerFx, *recEngine, *string) {
	t.Helper()
	var gotPath string
	eng := newRecEngine(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, systemOneAnswer)
	})
	f := newHandlerFx(t)
	f.local.add("m", newRecEngine(t, nil).addr())
	f.local.add("clef", eng.addr())
	f.capacity = fakeCapacity{
		{Name: "m", Engine: "llamacpp", Slots: 1, HealthyBackends: 1, Backends: 1, Ctx: 8192},
		{Name: "clef", Engine: "systemone", Slots: 1, HealthyBackends: 1, Backends: 1, Ctx: 16384, Modality: meshapi.ModalityDecision},
	}
	f.localMod = func(model string) string {
		if model == "clef" {
			return meshapi.ModalityDecision
		}
		return ""
	}
	peer := peerModel("clef", 2, 0)
	peer.Engine, peer.Modality = "systemone", meshapi.ModalityDecision
	f.reports.add("gb2", "127.0.0.1:1", time.Now(), peer)
	f.build()
	return f, eng, &gotPath
}

// A question travels verbatim: same path, same body, answered from a local
// free slot.
func TestSystemOneLocalAnswer(t *testing.T) {
	f, eng, gotPath := decisionFx(t)
	rec := f.do(http.MethodPost, meshapi.PathSystemOne, systemOneReq)
	if rec.Code != http.StatusOK || rec.Body.String() != systemOneAnswer {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if *gotPath != meshapi.PathSystemOne {
		t.Errorf("engine saw path %q", *gotPath)
	}
	if body, _ := eng.last(); body != systemOneReq {
		t.Errorf("engine body = %q", body)
	}
	if c := f.counters.Get("clef"); c.Requests != 1 {
		t.Errorf("counters = %+v", c)
	}
	evs := f.requestEvents()
	if len(evs) == 0 {
		t.Fatal("no prompt history for a client question")
	}
	if e, ok := f.log.GetPrompt(evs[0].RequestID); !ok || !strings.Contains(e.Prompt, "due 2026-12-01") {
		t.Errorf("prompt history = %+v", e)
	} else if !strings.Contains(e.Output, `"input_tokens":324`) {
		t.Errorf("output history = %+v", e)
	}
}

// A chat completion named at the decision model is refused at once, with the
// door that does answer it named in the message.
func TestChatToDecisionModelIs400(t *testing.T) {
	f, _, _ := decisionFx(t)
	start := time.Now()
	rec := f.do(http.MethodPost, meshapi.PathChatCompletions, `{"model":"clef","messages":[{"role":"user","content":"hi"}]}`)
	want := `model "clef" is decision-only (modality decision): it does not accept /v1/chat/completions; ` +
		`it is served by node(s) gb2, self — ask it typed questions with POST /v1/systemone`
	e := errorOf(t, rec)
	if rec.Code != http.StatusBadRequest || e.Code != meshapi.ErrCodeModelModality || e.Message != want {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("answered after %s: it must not queue", d)
	}
}

// The mirror: a question named at the text model is refused, and the answer
// says a decision model is what answers those.
func TestSystemOneToTextModelIs400(t *testing.T) {
	f, _, _ := decisionFx(t)
	rec := f.do(http.MethodPost, meshapi.PathSystemOne, `{"model":"m","state":{}}`)
	want := `model "m" is text-only (modality text): it does not accept /v1/systemone; ` +
		`it is served by node(s) self — it generates text; a decision model answers /v1/systemone questions`
	e := errorOf(t, rec)
	if rec.Code != http.StatusBadRequest || e.Code != meshapi.ErrCodeModelModality || e.Message != want {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// An alias may target a decision model: the decision resolver's answer wins
// where the text resolver would refuse the target. The engine sees the real
// name; the history names both.
func TestSystemOneViaAlias(t *testing.T) {
	_, eng, _ := decisionFx(t)
	f2 := newHandlerFx(t)
	f2.local.add("clef", eng.addr())
	f2.capacity = fakeCapacity{{Name: "clef", Engine: "systemone", Slots: 1, HealthyBackends: 1, Backends: 1, Ctx: 16384, Modality: meshapi.ModalityDecision}}
	f2.localMod = func(string) string { return meshapi.ModalityDecision }
	f2.resolve = func(requested string) (string, string, error) {
		if requested == "judge" {
			return "", "", &api.ResolveError{Status: http.StatusServiceUnavailable, Type: "server_error", Message: `model "judge" not served by any node`}
		}
		return requested, "", nil
	}
	f2.resolveDecision = func(requested string) (string, string, error) {
		if requested == "judge" {
			return "clef", "judge", nil
		}
		return requested, "", nil
	}
	f2.build()
	rec := f2.do(http.MethodPost, meshapi.PathSystemOne, `{"model":"judge","state":{"a":1}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if body, _ := eng.last(); !strings.Contains(body, `"model":"clef"`) || strings.Contains(body, `"judge"`) {
		t.Errorf("engine body = %q: the alias must be rewritten", body)
	}
	evs := f2.requestEvents()
	if len(evs) == 0 {
		t.Fatal("no prompt history")
	}
	if e, ok := f2.log.GetPrompt(evs[0].RequestID); !ok || e.Model != "clef (alias judge)" {
		t.Errorf("history model = %+v", e)
	}
	// A chat turn through the same alias still gets the text resolver's 503.
	rec = f2.do(http.MethodPost, meshapi.PathChatCompletions, `{"model":"judge","messages":[]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("chat via alias: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// A forward carries the name the origin resolved and is not resolved twice;
// the strict-admission rule applies to questions as it does to chat.
func TestSystemOneForward(t *testing.T) {
	gb1 := memberAt("gb1", "127.0.0.1", meshapi.MemberAlive, false)
	f, eng, _ := decisionFx(t)
	f.members = fakeMembers{gb1}
	f.build()
	body := `{"model":"clef","state":{"a":1}}`
	rec := f.do(http.MethodPost, meshapi.PathSystemOne, body, fromMember("gb1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if got, _ := eng.last(); got != body {
		t.Errorf("engine body = %q, want it verbatim", got)
	}
	if evs := f.requestEvents(); len(evs) != 0 {
		t.Errorf("a forward recorded prompt history: %+v", evs)
	}
	// And a forward is never queued behind the slot: it is 429 at once.
	f2, _, _ := decisionFx(t)
	f2.members = fakeMembers{gb1}
	f2.build()
	l, err := f2.router.Pick(route.Request{Model: "clef", Decision: true})
	if err != nil {
		t.Fatalf("holding a decision slot: %v", err)
	}
	t.Cleanup(l.Release)
	start := time.Now()
	rec = f2.do(http.MethodPost, meshapi.PathSystemOne, body, fromMember("gb1"))
	if e := errorOf(t, rec); rec.Code != 429 || e.Message != "no free slot" || time.Since(start) > 200*time.Millisecond {
		t.Errorf("code=%d body=%q after %s", rec.Code, rec.Body.String(), time.Since(start))
	}
}

func TestSystemOneBadRequests(t *testing.T) {
	f, _, _ := decisionFx(t)
	if rec := f.do(http.MethodGet, meshapi.PathSystemOne, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: code=%d", rec.Code)
	}
	if rec := f.do(http.MethodPost, meshapi.PathSystemOne, `{"state":{}}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "model is required") {
		t.Errorf("no model: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := f.do(http.MethodPost, meshapi.PathSystemOne, `not json`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "not a JSON object") {
		t.Errorf("not json: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// The chat-facing surfaces do not advertise a decision model: neither the
// list, nor the discovery record the list renders, carries clef.
func TestDecisionModelsAreNotListedForChatClients(t *testing.T) {
	f, _, _ := decisionFx(t)
	rec := f.do(http.MethodGet, "/v1/models", "")
	var resp meshapi.ModelsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range resp.Data {
		got = append(got, e.ID)
	}
	if strings.Join(got, " ") != "m" {
		t.Errorf("/v1/models = %v, want m only", got)
	}
}

// The fleet view does list it, with its modality on the model and every host.
func TestFleetCarriesDecisionModality(t *testing.T) {
	f, _, _ := decisionFx(t)
	rec := f.do(http.MethodGet, meshapi.PathFleetCapacity, "")
	var resp meshapi.FleetCapacityResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	m := model(t, resp, "clef")
	if m.Modality != meshapi.ModalityDecision || m.Engine != "systemone" {
		t.Errorf("clef = %+v", m)
	}
	if h := host(t, m, "self"); h.Modality != meshapi.ModalityDecision {
		t.Errorf("self = %+v", h)
	}
	if !strings.Contains(rec.Body.String(), `"modality":"decision"`) {
		t.Errorf("body: %s", rec.Body.String())
	}
	if tm := model(t, resp, "m"); tm.Modality != "" {
		t.Errorf("the text model carries modality %q", tm.Modality)
	}
}

// The byte scan for media in a question: the data-URL spellings and the
// chat-shaped image_url part, and nothing else.
func TestSystemOneHasImage(t *testing.T) {
	yes := []string{
		`{"model":"c","state":{"files":[{"data":"data:image/png;base64,AAA"}]}}`,
		`{"model":"c","state":{"audio":"data:audio/wav;base64,AAA"}}`,
		`{"model":"c","state":{"messages":[{"content":[{"type":"image_url","image_url":{"url":"http://x/y"}}]}]}}`,
	}
	for _, b := range yes {
		if !systemOneHasImage([]byte(b)) {
			t.Errorf("hasImage(%s) = false", b)
		}
	}
	no := []string{
		`{"model":"c","state":{"text":"the data field says nothing: data:image is not quoted here"}}`,
		`{"model":"c","state":{"image_path":"/srv/img.png"}}`,
	}
	for _, b := range no {
		if systemOneHasImage([]byte(b)) {
			t.Errorf("hasImage(%s) = true", b)
		}
	}
}

func TestSystemOnePromptText(t *testing.T) {
	if got := systemOnePromptText([]byte(`{"model":"c","state":{"a":1}}`)); got != `{"a":1}` {
		t.Errorf("prompt = %q", got)
	}
	if got := systemOnePromptText([]byte(`{"model":"c"}`)); got != "" {
		t.Errorf("absent state = %q", got)
	}
	if got := systemOnePromptText([]byte(`broken`)); got != "" {
		t.Errorf("broken body = %q", got)
	}
}
