package supervisor

// modelModality is a model's modality on this node: what its backends agree
// on, whatever their health. Unlike the image answer, which is a live
// reading that means nothing from a backend that is not serving (modelImages
// filters on StateHealthy), the value is set at launch from the engine's
// static answer to the Spec (backend.go) and never changes during a
// backend's life — so a loading or respawning backend knows it as well as a
// healthy one, and that is exactly why: the router asks this to keep chat
// requests away from a model that is loading a decision checkpoint, where a
// healthy-only filter would make the model look like text and answer the
// first questions of a cold start with a 400 instead of a wait. A
// disagreement is a bug in an engine rather than a state of the fleet, so
// the safe reading is to say nothing. "" is text.
func modelModality(views []backendView) string {
	mod, seen := "", false
	for _, v := range views {
		if seen && v.Modality != mod {
			return ""
		}
		mod, seen = v.Modality, true
	}
	if !seen {
		return ""
	}
	return mod
}

// Modality is a model's modality on this node: "" (text) for a model it does
// not run, for every engine that predates the capability, and for backends
// that cannot agree. The router asks it to keep chat requests away from a
// decision model's local backends, and decision requests away from text ones.
func (s *Supervisor) Modality(model string) string {
	m, ok := s.Model(model)
	if !ok {
		return ""
	}
	return modelModality(s.views(m))
}
