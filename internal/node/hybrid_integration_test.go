//go:build integration

package node

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/janit/viiwork/v2/mesh/meshtest"
	"github.com/janit/viiwork/v2/meshapi"
)

// The hybrid engine's backend is the test binary itself (the self-spawn
// precedent): the model's env sets NODE_HELPER=hybrid-backend and the engine
// launches os.Executable() with the subcommand's flags. TestMain serves the
// real backend against a fake node API (FAKE_HYBRID_API), which is this
// test's own httptest server — so the whole path runs: node -> supervisor ->
// hybrid-backend subprocess -> node API -> fake decision/chat models.

const hybridRules = `
steps:
  - name: gate
    model: gate-model
    systemone: true
    question: "is it drift"
    criteria: {"true": "y", "false": "n"}
    timeout: 5s
  - name: judge
    model: judge-model
    when: '{{ ge (index .Steps "gate" "p") 0.5 }}'
    prompt: 'judge: {{ .Input }}'
    timeout: 5s
    on_timeout: gate-answer
    on_error: gate-answer
  - name: gate-answer
    answer: 'drift: {{ if ge (index .Steps "gate" "p") 0.5 }}true{{ else }}false{{ end }} (p={{ index .Steps "gate" "p" }})'
`

// hybridModel renders one models[] entry: the hybrid plus the two models
// its rules call, all faked. The fake node API answers both legs from
// env-settable values.
func hybridModel(t *testing.T, dir string) string {
	t.Helper()
	rulesPath := filepath.Join(dir, "manager.yaml")
	if err := os.WriteFile(rulesPath, []byte(hybridRules), 0o644); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`  - name: manager
    engine: hybrid
    path: %q
    context: 32768
    parallel: 2
    env:
      NODE_HELPER: hybrid-backend
      FAKE_HYBRID_P: "0.9"
      FAKE_HYBRID_CHAT: "the judge's verdict"
`, rulesPath)
}

// TestHybridServesRuns the whole path: the node starts the hybrid backend
// (the test binary as hybrid-backend), the backend calls the node's own API
// for its legs, and a client's chat request to the hybrid comes back with
// the program's answer — both branches, over the p threshold.
func TestHybridServes(t *testing.T) {
	dir := t.TempDir()
	models := hybridModel(t, dir)
	tn := startNodeYAML(t, meshtest.NewNetwork(), "n1", []string{models}, "", nil)
	t.Cleanup(func() { t.Logf("node log:\n%s", tn.log.String()) })

	// Wait for the hybrid's backends to be healthy.
	until(t, 20*time.Second, "hybrid healthy", func() bool {
		st := tn.status(t)
		m, ok := modelOf(st, "manager")
		return ok && len(m.Backends) > 0 && m.Backends[0].Status == meshapi.StatusHealthy
	})
	// The gate leg answers p=0.9 (FAKE_HYBRID_P): the judged branch, whose
	// walk ends on the gate-answer template.
	resp, err := http.Post(tn.url(meshapi.PathChatCompletions), "application/json",
		strings.NewReader(`{"model":"manager","messages":[{"role":"user","content":"the evidence"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if len(out.Choices) == 0 || !strings.Contains(out.Choices[0].Message.Content, "drift: true") {
		t.Errorf("answer = %q", out.Choices[0].Message.Content)
	}

	// The model is in /v1/models like any text model, and in the capacity
	// report with its slots.
	var modelsResp struct {
		Data []struct{ ID string } `json:"data"`
	}
	getJSON(t, tn.url(meshapi.PathModels), &modelsResp)
	found := false
	for _, m := range modelsResp.Data {
		if m.ID == "manager" {
			found = true
		}
	}
	if !found {
		t.Errorf("manager missing from /v1/models: %+v", modelsResp.Data)
	}
	var cap meshapi.CapacityResponse
	getJSON(t, tn.url(meshapi.PathCapacity), &cap)
	has := false
	for _, m := range cap.Models {
		if m.Name == "manager" && m.Slots >= 1 {
			has = true
		}
	}
	if !has {
		t.Errorf("manager missing from /v1/capacity with slots: %+v", cap.Models)
	}
}

// TestHybridAliasTarget checks an alias may target a hybrid: the resolver's
// pipeline block must not catch it (a hybrid is a real model of the mesh).
func TestHybridAliasTarget(t *testing.T) {
	dir := t.TempDir()
	models := hybridModel(t, dir)
	tn := startNodeYAML(t, meshtest.NewNetwork(), "n1", []string{models}, "", nil)
	t.Cleanup(func() { t.Logf("node log:\n%s", tn.log.String()) })

	until(t, 20*time.Second, "hybrid healthy", func() bool {
		st := tn.status(t)
		m, ok := modelOf(st, "manager")
		return ok && len(m.Backends) > 0 && m.Backends[0].Status == meshapi.StatusHealthy
	})
	t.Logf("node log:\n%s", tn.log.String())

	// Write the alias through the node's own API (open mesh: loopback write).
	body := `{"name":"boss","target":"manager"}`
	req, err := http.NewRequest(http.MethodPut, tn.url(meshapi.PathAliases+"/boss"), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("alias write = %d", resp.StatusCode)
	}

	// A request for the alias resolves to the hybrid and answers like it.
	resp2, err := http.Post(tn.url(meshapi.PathChatCompletions), "application/json",
		strings.NewReader(`{"model":"boss","messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&out)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("alias request = %d", resp2.StatusCode)
	}
	if len(out.Choices) == 0 || !strings.Contains(out.Choices[0].Message.Content, "drift:") {
		t.Errorf("alias answer = %q", out.Choices[0].Message.Content)
	}
}
