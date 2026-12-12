# Hybrid models: a rule program over the fleet

A **hybrid** is a fake model in the spirit of an alias being a fake model that
is a link: one model name clients call like any other model — `/v1/models`,
`viiwork top`, autodiscovery, aliases, the mesh — but behind it sits a **group
of real endpoints and a rule program written in the configuration**. It is a
real `models[]` entry with a real engine, `hybrid`: the engine's launchable
backend is a small Go process with no weights that calls other models and
applies the rules.

The first use case is the scope-drift judgement: gate with a decision model
(`engine: systemone`, `POST /v1/systemone`, ~0.2 s), judge with a chat model
only when the gate's probability earns it, and answer from the gate alone when
the judge is down.

```yaml
models:
  - name: manager                # clients call this like any model
    engine: hybrid
    path: /etc/viiwork/hybrid/manager.yaml   # NOT weights — the rule program
    parallel: 2                  # concurrent judgements (slots)
    context: 32768               # what the mesh publishes; the judge's real cap
```

`path` names the operator's rules file (the `strata` precedent: the path is
config, not weights, and the node does not interpret it — the engine validates
it before a backend starts, so bad rules refuse the model up front).

## The rules file

`<name>.yaml`, one document:

```yaml
steps:
  - name: gate
    model: clef-flash            # any mesh model, chat or decision
    systemone: true              # POST /v1/systemone; result = {p, verdict}
    question: "Is this real drift?"
    criteria:
      "true":  "real drift: work moving away from the plan or the release milestone, or the critical path truly not moving"
      "false": "every flag is a false alarm of the kinds described"
    timeout: 15s
  - name: judge
    model: glm-5.3-flash
    when: '{{ ge (index .Steps "gate" "p") 0.5 }}'   # rule over step results
    prompt: |
      You are the drift judge. Evidence: {{ .Input }}
      Past outcomes: {{ .Steps }}
    temperature: 1.0
    timeout: 140s
    on_timeout: gate-answer
    on_error: gate-answer
  - name: gate-answer
    answer: 'drift: {{ if ge (index .Steps "gate" "p") 0.5 }}true{{ else }}false{{ end }} (gate only, p={{ index .Steps "gate" "p" }})'
```

### Keys

| key | on step kind | meaning |
|---|---|---|
| `steps[]` | — | ordered; each step is a call step (`model:`) or an answer step (`answer:`) |
| `name` | all | unique; referenced by `when` and `on_*` |
| `model` | call | a mesh model name (chat or decision). A step may not name the hybrid itself — the loop guard refuses it at load and at run |
| `systemone` | call | `true` → `POST /v1/systemone` with `question`/`criteria`; the result is `{p, verdict}`. False or absent → `POST /v1/chat/completions` with `prompt` |
| `question`, `criteria` | systemone steps | required together; `criteria` maps option labels to what each means |
| `choices` | systemone steps | in place of `criteria`: a map of at least two labels (no whitespace) to what each means. The step asks one `choice` question and its result is `{choice, probabilities, confidence, p}`, `p` being the chosen label's probability; it has no `verdict` and takes no `threshold`. A label the model answers that was not offered is an error (`on_error` applies) |
| `prompt` | chat steps | a Go `text/template` over `.Input` and `.Steps`, inline |
| `temperature` | chat steps | passed through |
| `json_output` | chat steps | parse the reply as JSON into the step result |
| `threshold` | systemone steps | the verdict cut: `verdict = p >= threshold`, default 0.5 |
| `when` | all | a template rendered to a boolean over `.Steps`/`.Input`; false skips the step |
| `timeout` | call steps | duration; default 60s |
| `on_timeout`, `on_error` | call steps | name of a later step to jump to; default abort |
| `answer` | answer steps | the terminal reply template |
| `passthrough` | chat call steps | `true` → the step ends the run by forwarding the **client's whole request** (messages, system prompt, tools, `stream`, every parameter) to `model` with only the model name changed, and relaying the reply as that model wrote it. Takes no `prompt`, `temperature`, `json_output`, `on_timeout` or `on_error`; `timeout` applies only when set |
| `strip_words` | passthrough steps | words removed from the text of every user message before the forward (routing keywords the model should not see) |
| `input` | gate and chat steps | a template whose result the step sends in place of the last user message; `'{{ .First }}'` is the conversation's first user message, so a re-grade (after a pin expired or the backend restarted) judges the task that opened the conversation, not a turn that is only a tool's result. `max_input_chars` applies to the result. Default: the last user message |
| `max_input_chars` | gate and chat steps | caps the input the step sends; a longer one keeps its first quarter and last three quarters of the cap with a marker naming how much was left out, so a decision model with a fixed batch still sees the ask at either end of a long pasted turn. Characters, not tokens: code runs about 3 characters a token, dense data about 1. Default 0: whole. At least 200 |
| `wait` | passthrough steps | duration; while the model refuses as busy (429/503 before the first byte) the step keeps asking until `wait` has passed. Default 0: ask once |
| `on_busy` | passthrough steps | name of a later passthrough step that takes this one request when the model is still busy after `wait`; the sticky pin stays on this step |

### Template data

- `{{ .Input }}` — the request's last user content: a string, or the text
  parts of an array of parts joined by newlines.
- `{{ .First }}` — the same for the conversation's first user message (the
  one that opened it); on a one-message request it equals `.Input`.
- Functions beyond text/template's built-ins: `contains`, `hasPrefix`,
  `hasSuffix` (the `strings` functions), `lower`, `trim`, `firstWord` and
  `lastWord` (the input's first and last whitespace-separated words: a
  keyword typed at either end of a message, which a client's title or
  summary request quoting that message mid-text does not have), and `has` (`{{ has .Steps "gate" }}`: whether a step produced a
  result — indexing an absent step gives nil, which no comparison accepts).
- `{{ .Steps }}` — a map of step name → result: `{p, verdict}` for a
  systemone step, `{choice, probabilities, confidence, p}` for a `choices`
  step (`{{ eq (index .Steps "gate" "choice") "hard" }}`, or a floor on the
  pick: `{{ ge (index .Steps "gate" "probabilities" "easy") 0.55 }}`),
  `{text}` (plus `{json}` when `json_output` parsed) for a
  chat step. A skipped or failed step is absent.

### Validation

The rules file is validated when the node loads the config and again when a
backend launches. Errors name the YAML path
(`manager.yaml: steps[1].when: ...`). The rules: unique step names; `when`
parses; `on_timeout`/`on_error` name a later step, and `on_busy` a later
passthrough step (`wait` and `on_busy` only on a passthrough step); a call
step needs `model`, an answer step needs `answer`, never both; a systemone
step needs `question` and either `criteria` or `choices` (at least two
labels, each with a meaning; no `threshold`); a step may not name the hybrid model
itself; and the program must have at least one terminal path (an `answer:`
step, or a call step that cannot be skipped).

## Behaviour

- The backend binds **127.0.0.1 only**, on the loopback port the node
  assigned, and answers to the model's name: a request naming any other model
  is a 400.
- `parallel` is the slot count. A request that finds no free slot is
  **refused with 429**, never queued inside the backend — the node's own
  routing treats that like any backend's refusal and retries before the
  first byte.
- `stream: true` streams the generating leg's SSE straight through to the
  client; the gate and answer steps flush as one chunk. A decision leg never
  streams (a question is one batch).
- A systemone leg sends `{"model", "state": <input>, "questions": {...}}` and
  reads `answers.<name>.noul` as `p`; the verdict is `p >= threshold`. The
  request travels the mesh like any question — the node that holds the
  decision model's slot answers it.
- A chat leg calls `POST /v1/chat/completions` through the node's own API,
  so the mesh routes it to whichever host has a free slot.
- The hybrid is a normal **text** model: it appears in `/v1/models`, earns
  capacity reports and dashboards, can be an alias target, and peers forward
  to it like any other model.

## Routing: passthrough steps

A hybrid whose steps end on `passthrough` is a **router**: the earlier steps
decide, and the client then talks to the chosen model as if it had named it.
History, tools and streaming are the client's own, so it suits chat clients
and coding agents, which a prompt-templated chat step (system = the rendered
prompt, user = `.Input`) does not. The reply's `model` field names the model
that answered. A session key (`X-Session-Affinity`, `X-Session-Id`) goes with
the forward, so the mesh keeps a session's turns on one warm cache.

**Fallback belongs to the alias table, not the rules.** Point a passthrough
step at an alias whose fallbacks say where to go when the target is not
served: the alias moves to a fallback only when no member serves the target,
and a target that is served but full queues. An `on_error` on a passthrough
step is refused, since once a byte is relayed there is nowhere to jump.

```yaml
steps:
  - name: gate-hard
    model: clef-flash
    systemone: true
    when: '{{ not (contains .Input "EFFORT_IS_HARD") }}'
    question: "Is this a hard coding task?"
    criteria: {"true": "hard: ...", "false": "not hard: ..."}
    timeout: 10s
    on_error: route-hard           # Clef down: fall through to the default
    on_timeout: route-hard
  - name: route-hard
    model: coder-hard              # an alias, e.g. GLM-5.3-Flash, fallback qwen3.8-flash-next
    passthrough: true
    when: '{{ or (contains .Input "EFFORT_IS_HARD") (and (has .Steps "gate-hard") (index .Steps "gate-hard" "verdict")) }}'
  - name: route-default
    model: coder-medium
    passthrough: true
```

**Sticky conversations** (`sticky:`, top level) keep a conversation on the
passthrough step its first routed turn took, so the routed model's host can
reuse that conversation's KV cache:

```yaml
sticky:
  ttl: 1h                                   # idle lifetime, default 1h
  unless: '{{ eq (lastWord .Input) "REROUTE" }}'   # true: run afresh and re-pin
```

A pinned turn skips the program (no gate's latency) and goes straight to the
step's model. A conversation is the client's `X-Session-Affinity` or
`X-Session-Id`, else a hash of its system and developer messages and its
first user message, which do not change as it grows; a client's title or
summary request has a different first message, so it is a conversation of
its own. Every forward carries that key as `X-Session-Affinity` when the
client sent none, so the mesh keeps the conversation on one host too. The
table holds 4096 conversations in the backend's memory; a restart forgets
them, and the next turn is routed afresh. A KV cache never moves between
models: a re-pin to another model reads the whole prompt once.

A passthrough step cannot follow a chat step that streamed: the client has
already received one model's reply.

**Waiting for a busy model** (`wait`, `on_busy`). A model that is served but
full is not a fallback case for the alias table, and without `wait` a busy
model's refusal reaches the client after the node's queue budget
(`routing.queue_timeout`, twice: once for the forward, once for the node's
retry of the hybrid). With `wait` the step keeps asking until the model takes
the request; each ask queues in the node for its queue budget, with a pause
of the refusal's `Retry-After` (one to five seconds) between asks. A forward
the node has admitted is never cut by `wait`. When `wait` runs out,
`on_busy` names the step that takes this one turn; the conversation stays
pinned to the waiting step, so its next turn asks the same model first.

```yaml
  - name: route-hard
    model: routing-coder-hard
    passthrough: true
    wait: 5m                      # a hard question waits for the big model
    on_busy: route-medium         # still busy after 5m: this turn goes to medium
```

**Failing loudly** (`availability:`, top level). An alias falls back while
its target is unserved, and a gate's `on_error` sends requests on without
it, and neither tells the client. With `fail_after` set, the backend polls
the node's `/v1/fleet/capacity` and `/v1/aliases` every 15 seconds and
remembers since when each model a step calls has had no fresh host with a
slot (an alias by its own target, not its fallbacks). Once a model has been
unavailable that long, a request that needs it gets a **500**, error code
`model_unavailable`, naming the step and the model, instead of the fallback:
a passthrough step's model before the forward (including an `on_busy`
target), and a call step that failed during the run. A request whose route
does not touch the model is served as before, and the first poll that sees
the model again ends the refusals. A node view that cannot be read changes
nothing: "cannot say" is not "unavailable".

```yaml
availability:
  fail_after: 15m
```

Every routing decision is one line in the node's log under the backend's
id: the conversation (a short hash of its key), the step and model, and why
(`pinned`, the gates' verdicts, `<gate>=error` for a gate that was asked
and failed, or `no gate asked` when a keyword or a `when` chose), plus a line when a step waits, hands a turn to `on_busy`, is
refused, or when a model becomes unavailable or is served again.

## What it is not

- **Not a pipeline.** A pipeline is node-local and dispatched before alias
  resolution; a hybrid is a model of the mesh — published, routable,
  aliasable, visible from every node.
- **Not a rule DSL.** The only logic is `when` (a template rendered to a
  boolean) and the `on_timeout`/`on_error` jumps. A rule program that needs
  more than that is a program, and belongs in the client.
- **Not a cache.** Every request runs the program from the top; a gate result
  is not remembered between requests.