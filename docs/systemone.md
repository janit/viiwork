# Decision models: `/v1/systemone`

A **decision model** does not chat. It is given a structured *state* — a
JSON document describing the thing being decided about — and a list of
**typed questions**, and it answers them in one JSON document: constrained
choices with confidences, numeric scores, yes/no calls. This is llama.cpp's
`/v1/systemone` endpoint for TypeSafe-style decision checkpoints; viiwork
exposes it to the whole mesh as `POST /v1/systemone`, with the engine
`systemone`.

The reference model is **clef-flash (9B)**: `Clef-Flash-Q8_0.gguf` on one
RTX A4000 answers a 324-token billing question with the invoice choice at
0.98 and an urgency score, in a single pass.

It is a **modality**, not a dialect (v2.13's `modality` mechanism, one value
further: `meshapi.ModalityDecision`):

- A node running one publishes the model with `modality: "decision"` on
  `/v1/capacity`, `/v1/status` and the fleet view, from the moment its
  backends launch — before the first probe, so a question during a cold load
  queues instead of being refused.
- The model does **not** appear in `/v1/models`, `/api.json` or
  `/v1/model/info`: a chat client must not be offered a model that answers
  501. `/mesh` badges it "decision only" and gives it no chat link; `/chat`
  cannot reach it.
- A chat completion naming it is refused **400** with code
  `model_modality`, naming the nodes that serve it and pointing at
  `POST /v1/systemone`. The mirror is just as firm: a `/v1/systemone`
  question naming a text model is refused 400, never queued.

## Asking a question

`state` is the thing asked about; `questions` is an object keyed by
question id, each one `type` (`choice`, `score`, `noul`) with
`instructions` and, for `choice`, a `criteria` map of options and, for
`score`, a `criteria` array of 2 to 10 legend levels. This is llama.cpp's
own request schema — viiwork does not touch it:

```bash
curl -s http://node:8086/v1/systemone -d '{
  "model": "clef-flash",
  "state": {"from": "ACME", "text": "invoice due 2026-12-01, please expedite"},
  "questions": {
    "route":   {"type": "choice", "instructions": "which team owns this",
                "criteria": {"billing": "money", "shipping": "logistics", "technical": "product"}},
    "angry":   {"type": "noul", "instructions": "is the customer angry"},
    "urgency": {"type": "score", "instructions": "how urgent",
                "criteria": ["can wait", "this week", "today", "right now"]}
  }
}'
```

```json
{
  "model": "clef-flash",
  "answers": {
    "route":   {"type": "choice", "choice": "billing", "probabilities": {"billing": 0.977, "shipping": 0.015, "technical": 0.009}, "confidence": 0.965},
    "angry":   {"type": "noul", "noul": 0.417},
    "urgency": {"type": "score", "score": 2.21, "legend": {"0": "can wait", "1": "this week", "2": "today", "3": "right now"}, "confidence": 0.21}
  },
  "usage": {"input_tokens": 324, "output_tokens": 0}
}
```

What the endpoint does and does not do:

- **One document, no stream.** A question is one batch, so
  `output_tokens` is always 0 and there is nothing between request and
  reply. `?task=` or the `X-Viiwork-Task` header tags the request for the
  dashboards, as a chat turn's task does.
- **The body is the model's business.** viiwork reads only `model` (and
  byte-scans for media, below) and forwards the rest verbatim — including
  to the node that actually runs the model. A malformed question is the
  engine's 400, not the node's.
- **It is not a C8 dialect.** A dialect's contract is that everything past
  the edge is OpenAI, but there is nothing to translate: a decision-only
  checkpoint refuses text generation outright (501), so a question cannot
  become a chat completion and back. The mesh therefore forwards
  `/v1/systemone` **verbatim** between nodes, and every routing rule lives
  on the modality.
- **A question occupies a slot** like a generation does: strict admission
  as a forward (free slot or an immediate 429, never forwarded again, never
  queued at the receiver), the origin queue, the refusal marks, the counters
  and the cost accounting are the chat path's, reused.
- **History:** the prompt history shows the question's `state` as the
  prompt and the answer document as the output; an aliased question records
  `<model> (alias <alias>)`.

Routing follows the same two rules as every other modality. A decision
request is offered only hosts that **say** `decision` for the model — an
absent modality is not evidence, exactly as with the image answer — and a
full decision host is waited for rather than replaced by a text host that
happens to share the name. A `?host=` pin to a wrong-modality host gets the
400, not a forward. Aliases may target decision models: the resolver keeps
them away from each other (an alias reachable from `/v1/systemone` may
target a decision model; its fallbacks must be decision-listed too, so a
question never falls back to a text model).

A question whose state carries media (a `data:image/` or `data:audio/` URL,
or an `image_url` part) takes the image-class rule: hosts that read images
are preferred, decided by the engine's answer about its mmproj.

## Configuring one

The `systemone` engine drives `llama-server` like `llamacpp` does — same
slots, same GPU pinning, same probes — with two differences baked in: the
backends are launched with `--slots` and the decision prompt cache left
off, and the readiness probe reads `/models` and calls the backend ready
only when the loaded checkpoint reports `decisions` in its
`output_modalities`. A text checkpoint in a `systemone` model is a startup
failure that names itself, not a model that answers 501 forever.

```yaml
models:
  - name: clef-flash
    engine: systemone
    path: /models/Clef-Flash-Q8_0.gguf
    gpus: [0]
    context: 16384           # per slot, as everywhere
    parallel: 4
    # systemone:
    #   binary: llama-server # must be llama.cpp >= b12973, the first build
    #                        # with /v1/systemone; the node refuses to stage
    #                        # an older one
    #   threads: 0           # 0 = auto (physical cores / backends)
    #   mmproj: /models/mmproj-clef.f16.gguf   # only if the questions carry images
```

`gpus: []` runs the CPU backend (`--n-gpu-layers 0`). The version gate is
per model: staging checks `llama-server --version` only for models that
actually use the engine, and a node one build behind answers those questions
itself rather than taking the model.

## Reading it from another node

Any node answers `POST /v1/systemone` for any decision model in the mesh;
there is nothing to enable on the entry point. A client pointed at the
fleet discovers decision models from `/v1/fleet/capacity` — the list that
does carry them, with their `modality` and their hosts — and from
`/v1/status` and `/mesh` for one node or the cluster view.

## What it is not

- **Not a text model with a prompt trick.** If the checkpoint generates
  text, run it under `llamacpp` and prompt it; the modality says the
  opposite of what the weights can do otherwise.
- **Not viiwork-voice.** A voice model holds a *session* on its host;
  a decision model is stateless per question and routes like any other
  model. The mechanism (a modality the router honours) is shared; the
  lifetime rules are not.
- **Not a second dialect.** The C8 seam stays a translation contract;
  `/v1/systemone` is a first-class inference path that travels unchanged.

A decision model is also the natural first step of a **hybrid**
([hybrid.md](hybrid.md)): a hybrid rule program can call one with
`systemone: true`, and the question travels the mesh like any question.
