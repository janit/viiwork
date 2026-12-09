package route

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/janit/viiwork/v2/mesh/capacity"
	"github.com/janit/viiwork/v2/meshapi"
)

var (
	// ErrNotText: the model exists in the fleet, but no host serves it for
	// text inference; every host that lists it publishes another modality
	// (a voice session model, an image generator, a decision model). A
	// *ModalityError carries the detail.
	ErrNotText = errors.New("route: model is not served for text inference")
	// ErrNotDecision (v2.16): the mirror, for a request that wants
	// /v1/systemone answers and named a model every host serves as text.
	ErrNotDecision = errors.New("route: model is not served as a decision model")
)

// ModalityError is ErrNotText or ErrNotDecision (per the request's want)
// with what a client needs to go elsewhere: the modality the model is served
// with and the nodes that serve it. With a pin it names the pinned node
// alone, which is the whole question then.
type ModalityError struct {
	Model    string
	Modality string
	Nodes    []string // sorted
	Host     string   // the ?host= pin, "" = none

	// wants is what the refused request asked for: text (false) or decision
	// (true). It decides which sentinel Unwrap returns.
	wants bool
}

func (e *ModalityError) Error() string {
	return fmt.Sprintf("route: model %q is %s-only on %s", e.Model, e.Modality, strings.Join(e.Nodes, ", "))
}

func (e *ModalityError) Unwrap() error {
	if e.wants {
		return ErrNotDecision
	}
	return ErrNotText
}

// textModel reports whether a report's entry is a model this router may send
// text inference to. Every peer rule goes through it, so a voice or image
// model never becomes a candidate however its slots look. Absent is text; an
// unknown modality is not (meshapi.IsTextModality).
func textModel(mc meshapi.ModelCapacity) bool { return meshapi.IsTextModality(mc.Modality) }

// matches reports whether an entry of the given published modality may serve
// a request that wants decision answers (true) or text (false). A decision
// request goes only to hosts that SAY decision: an absent modality cannot
// say it, exactly as an absent image answer cannot say yes — a node that
// predates the decision modality has never served a question anyway, so the
// silence is not evidence.
func matches(modality string, wantDecision bool) bool {
	if wantDecision {
		return modality == meshapi.ModalityDecision
	}
	return meshapi.IsTextModality(modality)
}

// modalityMatch is matches over a report's entry.
func modalityMatch(mc meshapi.ModelCapacity, wantDecision bool) bool {
	return matches(mc.Modality, wantDecision)
}

// localModality is this node's published modality for a model it runs; "" is
// text. A nil hook, or a model it does not run, is also "" — the caller
// already knows whether the model exists here from Local.Backends.
func (r *Router) localModality(model string) string {
	if r.c.LocalModality == nil {
		return ""
	}
	return r.c.LocalModality(model)
}

// modalityError builds the refusal for a model that is listed only with the
// wrong modality: by every report naming it, by this node's own backends, or
// by the pinned host. Only on the error path, so it may allocate.
func (r *Router) modalityError(req Request, reports []capacity.Report) error {
	e := &ModalityError{Model: req.Model, Host: req.Host, wants: req.Decision}
	note := func(node, mod string) {
		if mod == "" {
			mod = meshapi.ModalityText // absent means text; the client hears the word, not the blank
		}
		e.Nodes = append(e.Nodes, node)
		// Deterministic when hosts disagree: the smallest name, the fleet
		// view's rule.
		if e.Modality == "" || mod < e.Modality {
			e.Modality = mod
		}
	}
	for _, rep := range reports {
		if rep.Node == r.c.Self || (req.Host != "" && rep.Node != req.Host) {
			continue
		}
		mc, has := rep.Model(req.Model)
		if !has || modalityMatch(mc, req.Decision) {
			continue
		}
		note(rep.Node, mc.Modality)
	}
	if req.Host == "" || req.Host == r.c.Self {
		if _, _, lok := r.c.Local.Backends(req.Model); lok {
			if m := r.localModality(req.Model); !matches(m, req.Decision) {
				note(r.c.Self, m)
			}
		}
	}
	slices.Sort(e.Nodes)
	return e
}
