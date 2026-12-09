package meshapi

import "net/url"

// Endpoint paths every node serves. Constants, because both ends of the wire
// use them: a node routes on them and, as a peer, dials them.
const (
	PathStatus          = "/v1/status"
	PathCluster         = "/v1/cluster"
	PathCapacity        = "/v1/capacity"
	PathFleetCapacity   = "/v1/fleet/capacity"
	PathModels          = "/v1/models"
	PathChatCompletions = "/v1/chat/completions"
	PathCompletions     = "/v1/completions"
	PathEmbeddings      = "/v1/embeddings"

	// PathSystemOne (v2.16) is the decision-model endpoint: a POST asks a
	// model of modality "decision" typed questions about a state and gets
	// one JSON document of answers back. It is not a C8 dialect — there is
	// no translation to or from OpenAI to make (a decision-only engine
	// refuses text generation entirely) — so the mesh forwards it verbatim
	// between nodes, and only hosts that publish the decision modality for
	// the model see it as a candidate. See docs/systemone.md.
	PathSystemOne      = "/v1/systemone"
	PathHealth         = "/health"
	PathActivity       = "/v1/activity"
	PathActivityStream = "/v1/activity/stream"
	PathMeshStream     = "/v1/mesh/stream"
	PathPrompts        = "/v1/prompts"
	PathMeshPrompt     = "/v1/mesh/prompt"
	PathPower          = "/v1/power"
	PathMeshPower      = "/v1/mesh/power"

	// PathUpdate is GET (status); stage, activate and rollback are POSTs
	// below it, authorised like alias writes.
	PathUpdate         = "/v1/update"
	PathUpdateStage    = "/v1/update/stage"
	PathUpdateActivate = "/v1/update/activate"
	PathUpdateRollback = "/v1/update/rollback"

	// PathModelsDown and PathModelsUp (v2.7.1) park and unpark this node's
	// models: POSTs with a ParkRequest, authorised like alias writes.
	PathModelsDown = "/v1/models/down"
	PathModelsUp   = "/v1/models/up"

	// PathAliases is GET (list) on its own, and PUT/DELETE on
	// PathAliases+"/<name>"; revert is POST on AliasRevertPath(name).
	PathAliases       = "/v1/aliases"
	AliasRevertSuffix = "/revert"

	// PathKVShareManifest (GET) and PathKVSharePut (PUT) (v2.11) carry a
	// session's engine state between the members of a kv_share group: what a
	// node holds of a conversation, and a delta against it. Both take
	// ?model=&key=, and the put also &size=&digest= of the file it rebuilds.
	// Accepted only from members, authorised like a forward.
	PathKVShareManifest = "/v1/kvshare/manifest"
	PathKVSharePut      = "/v1/kvshare/put"
)

// Named SSE events on PathMeshStream.
const (
	SSEActivity = "activity" // carries a MeshEvent
	SSECluster  = "cluster"  // carries a ClusterResponse
)

// AliasPath is the write endpoint for one alias, with the name path-escaped.
func AliasPath(name string) string { return PathAliases + "/" + url.PathEscape(name) }

// AliasRevertPath is the revert endpoint for one alias.
func AliasRevertPath(name string) string { return AliasPath(name) + AliasRevertSuffix }
