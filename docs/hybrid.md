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
| `prompt` | chat steps | a Go `text/template` over `.Input` and `.Steps`, inline |
| `temperature` | chat steps | passed through |
| `json_output` | chat steps | parse the reply as JSON into the step result |
| `threshold` | systemone steps | the verdict cut: `verdict = p >= threshold`, default 0.5 |
| `when` | all | a template rendered to a boolean over `.Steps`/`.Input`; false skips the step |
| `timeout` | call steps | duration; default 60s |
| `on_timeout`, `on_error` | call steps | name of a later step to jump to; default abort |
| `answer` | answer steps | the terminal reply template |

### Template data

- `{{ .Input }}` — the request's last user content.
- `{{ .Steps }}` — a map of step name → result: `{p, verdict}` for a
  systemone step, `{text}` (plus `{json}` when `json_output` parsed) for a
  chat step. A skipped or failed step is absent.

### Validation

The rules file is validated when the node loads the config and again when a
backend launches. Errors name the YAML path
(`manager.yaml: steps[1].when: ...`). The rules: unique step names; `when`
parses; `on_timeout`/`on_error` name a later step; a call step needs `model`,
an answer step needs `answer`, never both; a systemone step needs
`question` and `criteria`; a step may not name the hybrid model itself; and
the program must have at least one terminal path (an `answer:` step, or a
call step that cannot be skipped).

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

## What it is not

- **Not a pipeline.** A pipeline is node-local and dispatched before alias
  resolution; a hybrid is a model of the mesh — published, routable,
  aliasable, visible from every node.
- **Not a rule DSL.** The only logic is `when` (a template rendered to a
  boolean) and the `on_timeout`/`on_error` jumps. A rule program that needs
  more than that is a program, and belongs in the client.
- **Not a cache.** Every request runs the program from the top; a gate result
  is not remembered between requests.