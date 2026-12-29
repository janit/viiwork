# Models and Hardware

What the reference fleet runs, what has been measured on it, and the hardware
rules those measurements imply. Numbers here are measured throughput, not
estimates.

Most of this document is about the gfx906 lane: 10x Radeon VII (16 GB HBM2) on a
mining-rig topology, running `llamacpp`. There, one hard constraint shapes every
recommendation: **a dense model whose weights plus KV cache do not fit in a
single 16 GB card pays a ~3x throughput tax** (validated on Qwen3.5-A3B Q4_K_M vs
Q3_K_M on the same GPU). Above that line, tensor-split across 2+ GPUs avoids the
tax at the cost of single-stream parallelism — see
[configuration.md](configuration.md#tensor-split-mode).

**That rule is a property of the engine and the card, not of viiwork.** The
fleet's `freetoken` lane breaks it deliberately: a sparse MoE far larger than one
card's VRAM runs on a *single* GPU by keeping only the hot experts resident and
streaming the rest from host memory. See
[Large models on one card](#large-models-on-one-card-freetoken-and-moe-offload).
The `strata` engine does the same for one model family on gfx906 itself, with
the layers split across a backend's cards: see
[Strata](#strata-one-moe-family-across-several-cards). Qwen4-35B-A3B, which
runs on both llama.cpp and Strata, is measured side by side on gfx906 and on
NVIDIA cards in [Qwen4-35B-A3B](#qwen4-35b-a3b).

- [What the reference fleet ran on 2026-09-13](#what-the-reference-fleet-ran-on-2026-09-13)
- [Large models on one card: FreeToken and MoE offload](#large-models-on-one-card-freetoken-and-moe-offload)
- [Flint and Qwen3.8-27B on one RTX 5090](#flint-and-qwen38-27b-on-one-rtx-5090)
- [Strata: one MoE family across several cards](#strata-one-moe-family-across-several-cards)
  - [Keeping conversations on an SSD](#keeping-conversations-on-an-ssd-strata)
  - [Sharing sessions between hosts](#sharing-sessions-between-hosts-kv_share)
- [Qwen4-35B-A3B](#qwen4-35b-a3b)
- [Basalt and colibri: MoE engines for one card](#basalt-and-colibri-moe-engines-for-one-card)
- [Models from viiwork-parrot](#models-from-viiwork-parrot)
- [Tuning rules measured on gfx906](#tuning-rules-measured-on-gfx906)
- [Validated production deployments](#validated-production-deployments)
- [Bring-ups in progress](#bring-ups-in-progress)
- [Single-GPU picks](#single-gpu-picks-16-gb)
- [Tensor-split picks](#tensor-split-picks-multi-gpu)

## What the reference fleet ran on 2026-09-13

Five models across a five-host ROCm mesh, read from `/v1/capacity` on
2026-09-13. The table below this one is the evaluation catalogue — measurements
for models that were benchmarked, whether or not they are deployed — so start
here for what is actually in service.

| Model | Spread | Context per slot | Role |
|---|---|---|---|
| `Qwen3.8-27B` | 2 hosts | 49152 | general coder and prose; behind `stable-coder` and `stable-prose` |
| `granite-4.2-8b` | 2 hosts | 16384 | fast utility model; behind `stable-granite` and `stable-factcheck` |
| `translategemma-27b-it` | 3 hosts, 3 backends each | 4096 | the translation lane; behind `stable-translate` |
| `gemma-4-31B-it` | 3 hosts | 6144 | prose |
| `Ornith-1.5-35B-A3B` | 1 host | 262144 | long context |

Two things this shows that the catalogue does not. **A model is usually served
by more than one host**, which is what lets a node forward a request rather than
queue it — spread is a routing property, not a redundancy nicety. And **context
per slot varies by an order of magnitude between models on the same hardware**,
because it is traded against slot count and VRAM per backend, not fixed by the
checkpoint.

Aliases are mesh-wide and resolve on whichever node a request reaches; see
[mesh.md](mesh.md#aliases). `viiwork alias ls` against any node prints the live table.

Those five are the ROCm hosts. The fleet also runs `vllm` on one host and
`freetoken` on two — all three engines in one mesh behind one API, which is what
v2.2.0 is. `strata` is the fourth engine, added later: see below.

## Models that read images

A chat request may carry a picture as an `image_url` content part. A backend
reads it only when it was started with the model's vision part, and from
v2.10.0 the mesh knows which backends were.

**Turning it on, per engine.**

| Engine | How | What the node says |
|---|---|---|
| `llamacpp` | `llamacpp.mmproj: /models/<projector>.gguf` (or `--mmproj` in `args`) | yes with a projector, no without; cannot say for a model fetched with `-hf` |
| `strata` | a `"vision"` section in the model's Strata JSON: `exe` (`strata-vision`), `mmproj`, `model`, `gpu`, `max_tokens`, and `threads` for a CPU encoder | what the server's `/health` reports as `images` |
| `vllm`, `freetoken` | the engine's own flags | cannot say |

Strata's encoder runs on the model's card (`"gpu": true`, about 700 MiB of
VRAM held back for it) or on the CPU (`"gpu": false`), which costs no VRAM.

**What the mesh does.** Each node publishes `images` per model: `true`,
`false`, or absent for "cannot say". A request with an image then goes:

1. to a host that says yes, waiting in the queue for it when it is full;
2. when no host says yes, to hosts that cannot say, as before v2.10.0;
3. when every host that serves the model says no, nowhere: the client gets
   `400` with `model "<name>" does not read images on any node`, or, with
   `?host=` naming a host that says no, `... does not read images on host
   "<host>"`.

So one name can be served with a projector on one node and without on
another, and a picture still lands where it can be read. A text request is
not affected by any of this.

**What to expect.** A request body is at most 32 MB, images included. The
prompt history keeps a request's text and not its images. How many tokens an
image costs and how well a model reads a screenshot depend on the model and
its projector.

### Measured: Strata with a CPU encoder on one RTX 5090

2026-10-13, one host: an RTX 5090 (32 GB), 128 CPU threads, 247 GB of RAM,
`qwen3.8-flash-next` (IQ3_XXS) under Strata v0.1.41 at 262144 tokens of
context and 4 slots. The card was full before the change (31992 of 32607
MiB). The vision section used the CPU encoder: `"gpu": false`,
`"threads": 64`, projector `mmproj-Qwen3.8-Flash-Next-BF16.gguf` (908 MB).

| | Text only | With the vision section |
|---|---|---|
| VRAM in use | 31992 MiB | 32000 MiB |
| RAM of the node's container | 58.8 GiB | 59.8 GiB |
| Load, park to healthy | not measured | 60 s, of which 30 s is the warm-up |
| One text request, 400 tokens out | 125 tok/s | 125 tok/s |
| Four text requests at once | 182 tok/s together | 185 tok/s together |
| Slots | 4 | 4 |

So the encoder cost this host no VRAM, no slot and no text speed.

A 1440x1000 PNG screenshot (26 KB) cost about 990 prompt tokens with
`"max_tokens": 1024` in the vision section, and about 290 with 300, Strata's
default for a CPU encoder. One request with the screenshot and a short
question took 6.5 s to answer with about 240 tokens; four at once took 7.6 s
and produced 142 tok/s together.

The screenshot was a web dashboard with a red rectangle drawn at the right
end of a titled band, and the question was which panel the rectangle is in.

- At 1024 image tokens, 7 of 8 answers placed the rectangle correctly (top
  right, above the row of cards, beside the intro text), and 5 of those 7
  named the band's title. One answer put it in the navigation bar.
- At 300 image tokens, 0 of 3 answers were right: all put it in or beside the
  navigation bar.

A screenshot with small text needs the larger budget. This is one image and
eleven answers on one model, enough to choose a setting and not enough to
call the model reliable at reading interfaces.

## Large models on one card: FreeToken and MoE offload

FreeToken's unit of deployment is **one card per process** — it has a
`--tensor-parallel-size` flag but rejects more than one GPU, and viiwork fails
the config rather than letting it die at load with a Python traceback. So it
cannot reach a large model the way llama.cpp does, by spreading layers across
cards.

It reaches them the other way: **the weights do not all have to be resident.**
For a sparse MoE, only the hot experts stay in VRAM and the rest stream from host
memory, so a checkpoint far larger than the card runs on one GPU. The strategy is
the `moe_backend` key:

```yaml
  - name: DeepSeek-V4-Flash
    engine: freetoken
    path: /models/DSV4-Flash-NVFP4
    gpus: [0, 1, 2]
    gpus_per_backend: 1      # three single-card backends
    context: 32768           # -> --max-seq-len-override
    parallel: 4              # -> --max-running-requests
    startup_timeout: 45m
    freetoken:
      memory_ratio: 0.90
      moe_backend: auto      # auto | fused | offload | cpu | hybrid
```

**Proven, not theoretical.** v2.2.0's release criterion was that a real model run
on the hardware it is meant for, and DeepSeek-V4-Flash serving from NVFP4
checkpoints on RTX 5090s is what met it. That lane took part in the 60-minute
fleet soak alongside the gfx906 and vLLM hosts — 104 slots, 7 models, all three
engines, 0.1x to 4x of capacity.

Four things to know before you plan one:

- **Loading is slow, and that is the offload working.** FreeToken loads weights,
  sizes its cache pools and captures CUDA graphs before it serves, and on an
  offload MoE backend it then fills the GPU expert cache from host memory. On the
  models this engine exists to run that is minutes to tens of minutes, which is
  why viiwork's default `startup_timeout` for `freetoken` is **30 minutes** — three
  times the llama.cpp default. Size it from your observed cold-load time.

- **The advertised context is not the servable context, and viiwork does not
  correct it.** On a live RTX 5090 capture, DeepSeek-V4-Flash advertises
  **1,048,576** tokens while the KV pool the engine actually built holds
  **64,128** — a factor of 16. FreeToken sizes that pool from the VRAM left after
  weights *and* the expert cache, so the ceiling is a property of the card and
  the checkpoint, not of the checkpoint alone. The node publishes the `context:`
  you wrote, so writing the advertised number gets you a mesh advertising it and
  a backend answering `400 context_length_exceeded`. **Set `context:` to what the
  card can actually serve**, and check `/v1/cache/status` on the backend to find
  out what that is.

- **Set `kv_reserve_tokens` on every offload model.** viiwork never generates
  `--moe-cache-auto`, but the engine turns it on itself whenever the strategy is
  offload, cpu or hybrid and no cache-sizing flag was given — which is what
  `moe_backend: auto` resolves to on a MoE model. The expert cache is
  MoE-priority and takes VRAM the KV cache needs, and `0` is not "no reserve":
  the flag is simply not generated and the engine keeps its own floor of 8192
  tokens, so the backend serves 8192 tokens however much context the node
  publishes. Set it to at least `context`, so one slot can always use the
  window the node advertises; `context × parallel` is the ceiling, every slot
  full at full context.

- **The first request after a fresh install compiles kernels.** A backend reports
  healthy, and then its first request takes a minute or more (85 s with Flint on
  an RTX 5090) while FreeToken builds what its prebuilt cache lacks. Later
  requests are fast, and so are later starts if the compiled kernels persist:
  `docker/compose.freetoken.yaml` mounts `~/.triton` and `~/.cache/flashinfer`
  for that. Send one request before you route real work.

Everything else — dtype, attention backend, MoE cache size, KV capacity, page
size, CUDA-graph sizes — FreeToken resolves from the checkpoint and the card, and
does it better than a config file can. That is why the `freetoken:` block is four
keys; anything else belongs in `models[].args`.

### Flint and Qwen3.8-27B on one RTX 5090

Both models ran on the same RTX 5090 (32 GB, limited to 450 W, EPYC 7B12) on
2026-10-31, each on FreeToken 0.2.1 and on llama.cpp master f5222f2, with two
slots of 131,072 tokens. Flint is the official 22.9 GB NVFP4 GGUF; Qwen3.8-27B
is the 17.6 GB Q4_K_M. Long prompts are Go source with one constant to find,
and no prompt shared a prefix with another.

| | Flint, FreeToken | Flint, llama.cpp | Qwen, FreeToken | Qwen, llama.cpp |
|---|---:|---:|---:|---:|
| Read tok/s at 50k | **7,767** | 5,076 | 3,402 | 2,714 |
| Read tok/s at 118k | **6,124** | 3,749 | 2,674 | 1,759 |
| Time to first token at 118k | **19 s** | 31 s | 48 s | 73 s |
| Decode tok/s at 50k | **173** | 167 | 68 | 61 |
| Decode tok/s at 118k | **153** | 137 | 57 | 47 |
| Decode tok/s per slot, both busy | 153 | **163** | 77 | 69 |
| Found the constant, 20k to 118k | 4 of 4 | 4 of 4 | 4 of 4 | 4 of 4 |
| Load | 51 s | **8 s** | 61 s | not timed |
| `response_format` (JSON mode) | no | **yes** | no | **yes** |

The Qwen numbers at 118k are from a 129k-token prompt, because its tokenizer
counts the same text about 10% longer. llama.cpp could not hold Qwen's two
131k slots in 32 GB at its default f16 KV (16 GB on top of the weights), so that
column uses `-ctk q8_0 -ctv q8_0`. Flint fits at f16 because its sliding-window
cache is compact.

**Coding.** Eight small Python tasks, three samples each, scored by hidden tests
in a sandbox with no network, with a budget of 20,000 tokens:

| Setup | Passed | Median tokens per task | Wall clock |
|---|---:|---:|---:|
| Flint, thinking on | **23 of 24** | 2,900 to 6,400, one task 622 | 463 s |
| Qwen3.8-27B, thinking off | 19 of 24 | 257 to 927 | **178 s** |
| Qwen3.8-27B, thinking on | 5 of 12, stopped after four tasks | ran out of budget 7 times in 12 | over 30 min |

Read this as a direction, not a benchmark: the tasks are few and were written
for this test, and the two rows that compare use different engines and
different thinking settings. Qwen's reasoning was not looping when it ran out:
it kept revisiting edge cases without repeating itself. Its thinking-off row is
the setting this page recommends for it.

**Which to run.**

- **On a Blackwell card with 32 GB, Flint on FreeToken.** It reads about twice
  as fast as Qwen and decodes more than twice as fast, and it passed the most
  tests. Use the NVFP4 GGUF:

  ```yaml
  - name: flint
    engine: freetoken
    path: /models/flint-nvfp4.gguf
    gpus: [0]
    context: 131072
    parallel: 2
    startup_timeout: 45m
    freetoken:
      kv_reserve_tokens: 262144   # context x parallel
  ```

  The ModelOpt export ([FutureMLS-Lab/flint-nvfp4-coldgptq](https://huggingface.co/FutureMLS-Lab/flint-nvfp4-coldgptq))
  passes the same chat, tool-call and long-prompt tests and reads about as fast,
  but decodes slower on the same card: 121 to 137 tok/s, and 95 per slot with
  both busy. It did not run the coding tasks.
- **If a client needs JSON mode, llama.cpp.** FreeToken has no constrained
  decoding and answers `response_format` with 400, for every model. Flint gives
  up about 40% of its long-prompt read speed for it, and little decode.
- **Qwen3.8-27B stays the pick for short replies with thinking off**, and on
  gfx906. It needed about a tenth of Flint's tokens per task here.

**Flint on gfx906.** It runs with llama.cpp b11804 on ROCm 7.14 on three Radeon
VIIs (`gpus_per_backend: 3`, 2 slots of 131,072 tokens, about 12 GB per card):
35 to 37 tok/s decode, and a read rate of about 920 tok/s at 20k that falls to
360 at 120k. Keep `-fa on`: with `-fa off` it produced garbage at 87k. Two cards
at the same context used 15 of 16 GB, which is too tight.

## Strata: one MoE family across several cards

[Strata](https://github.com/Niko1221/Strata) (MIT) serves one model family,
Qwen3.8-Flash-Next (a 125B-parameter sparse MoE) in several sizes and
fine-tunes. Like FreeToken it keeps the experts in host memory and the hot ones
on the card; unlike FreeToken a backend spans **several cards through a layer
split**, and it has a gfx906 build, so it runs on the Radeon VII hosts.
Since v2.14.0 both Strata images also carry a second build for Qwen4-35B-A3B,
from a pull request not yet in a release; see [Qwen4-35B-A3B](#qwen4-35b-a3b).

Each backend is a Python server that starts the C++ engine from a JSON config.
viiwork launches and probes the Python server; **`path` is that JSON file, not
the weights**:

```yaml
models:
  - name: qwen3.8-flash-next-coder
    engine: strata
    path: /s/run/strata-coder.json   # Strata's own JSON config
    gpus: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
    gpus_per_backend: 5              # two backends of five cards
    context: 131072                  # per slot
    parallel: 1
    startup_timeout: 45m
    env: {STRATA_ARENA_MMAP: "1"}    # needs --pcie-frac 0 in the JSON's args
    strata:
      dir: /opt/strata/terminal      # where serve/ is; required
      python: python3                # default
      warmup: 30s                    # default
```

- **The paths depend on the image.** The gfx906 image (`viiwork-strata`,
  built from source) and the CUDA image (`viiwork-strata-cuda`, on
  upstream's ready-made image) lay Strata out differently, and the model's block and
  the JSON must name what is in the image they run on:

  | | `viiwork-strata` (gfx906, Strata 0.2.44) | `viiwork-strata-cuda` (Strata 0.2.44) |
  |---|---|---|
  | `strata.dir` | `/opt/strata/terminal` | `/opt/strata/terminal` |
  | `strata.python` | `python3` (default) | `/opt/strata/terminal/python/bin/python3` |
  | JSON `"exe"` | `/opt/strata/build-906/strata` | `/opt/strata/components/engine/0.1.94-linux-x86_64-cuda-cuda13/strata` |
  | JSON `"cwd"` | `/opt/strata/terminal` | `/opt/strata/terminal` |
  | JSON `"lib_dirs"` | — | `["/opt/strata/components/engine/0.1.94-linux-x86_64-cuda-cuda13"]` |
  | expert profile | `/opt/strata/terminal/data/expert-profile.bin` | `/opt/strata/terminal/data/expert-profile.bin` |

  The engine directory is named for the engine package's version (0.1.94 in
  upstream's image of Strata 0.2.42 to 0.2.44; 0.1.96 in the kv_share fork's
  `v0.2.44-kvx9`, which names it for its own tree). With another image's
  paths the backend dies at launch. The gfx906 image's `dir`, `cwd` and
  profile were under `/opt/strata` up to Strata 0.2.15 (viiwork v2.13.0 and
  earlier), before upstream moved the server into `terminal/`. The CUDA
  image's paths were the `/opt/strata` checkout and
  `/opt/strata/.venv/bin/python` up to Strata 0.1.45 (viiwork v2.11.0-beta1
  and earlier).
- **One JSON serves every backend of the model.** The node passes host, port
  and cards as flags; the file's `host`, `port` and `gpu` are ignored. Leave
  `layer_split` out and Strata splits the layers itself; the measurements below
  used explicit split points.
- **The file must agree with the entry**, or the backend refuses to start and
  names the key: `model_name` (or an alias) with `name`, `--max-context` with
  `context`, and `lazy_load`, `idle_unload_s` and `api_key` off. See
  [configuration.md](configuration.md#models).
- **`parallel` is 1 to 8, and the JSON's `"parallel"` must say the same.**
  Each slot is a conversation of the full `context`, and every slot takes VRAM
  that the expert cache would otherwise hold, so a second slot can cost more
  speed than it gains; upstream's `docs/BATCHING.md` has the numbers. The
  engine runs fewer slots than asked when they do not fit and says so only in
  its log; the node publishes the count `/slots` lists, so look at
  `/v1/status` after a load. A request that is alone decodes on the engine's
  faster single path, and a second one moves both into batch slots. Needs
  Strata v0.1.41: an older build lists one slot whatever the file says.
- **Preparing the model is upstream's job.** The pack, the GGUF shards and the
  MTP layer come from Strata's own `setup.py`; viiwork does not fetch or build
  them. Images and their traps are in [BUILDS.md](../BUILDS.md).
- **Host RAM is part of the budget.** With `STRATA_ARENA_MMAP=1` the backends
  of one model share one 24 GB mapped expert file; two backends loaded used
  36 GB. Without it one instance held about 27 GB resident.
- **`--trim-stage-weights` is what fits the Coder on two cards.** Without it
  90% of the experts were resident and decode fell from 56 to 21 tok/s.
- **With three cards per backend, leave `--kv-resident` out.** The whole KV
  cache of a 262,144-token context is about 1 GiB at `--kv int8`, and three
  Radeon VIIs have the room. On gb3 (2026-10-05, three backends of three
  cards, three coding sessions for 25 minutes) total output rose from 37 to 60
  tok/s and decode at 40 to 80 thousand tokens of context from 31 to 57 tok/s;
  a 250,000-token cold prompt was read at 676 tok/s and left about 850 MiB
  free on the fullest card. `--prefill auto` was slower than `--prefill 4096`
  there: it borrowed expert-cache slots for its larger chunks and prompt
  reading fell to between a quarter and a half.
- **A backend waits 30 seconds after loading** (`strata: {warmup: 30s}`, phase
  `warming up`). The wait was added for `saving a checkpoint part failed` on
  Radeon VIIs and does not prevent it; `warmup: 0s` turns it off.
- **`saving a checkpoint part failed` on Radeon VIIs is fixed in the
  `viiwork-strata` image from Strata v0.1.40.1** (the gfx906 patch,
  [BUILDS.md](../BUILDS.md); upstream has the fix itself since v0.1.42). It was the first long prompt after a load, on a
  backend of more than one card: the engine saves a checkpoint every 16,384
  prompt tokens while another thread is still capturing its prompt graphs,
  and the ROCm runtime refuses that copy. An image built before that still
  fails that way, and the backend reloads.

### Measured on Radeon VII

The Coder (IQ1_M quant, 54 GB), 131,072 context, one slot per backend, on a
ten-card Radeon VII host with a 4-core EPYC 3151. Upstream's `benchmark.py`,
fresh prompts, 256-token outputs, Strata v0.1.39.

| Cards per backend | Prompt read tok/s (4K / 32K / 128K) | Decode tok/s (4K / 32K / 128K) | Time to first token, s |
|---|---|---|---|
| 2 | 124 / 265 / 254 | 48 / 42 / 37 | 33 / 124 / 505 |
| 4 | 282 / 747 / not run | 44 / 37 / not run | 15 / 44 / not run |
| 8 | 192 / 750 / 896 | 36 / 32 / 30 | 21 / 44 / 143 |
| 5, with a second five-card backend loaded | 212 / ~710 / 640–694 | 34 / 28–30 / 33 | 19 / 46 / 185–200 |

The two-card row is three runs per length, the four-card row two, the others
one. More cards read a long prompt faster and decode slower. **A cold 128K
prompt takes minutes to the first token** on any of these layouts, so size
`routing.queue_timeout` and client timeouts for it.

Under viiwork, on the same host as two backends of five cards:

- Both backends were healthy about 10 minutes after start; loads are serial,
  3.5 minutes each, about 6 on the first start that writes the mapped expert
  file.
- Pinning holds: each backend's engine processes sat on its own five cards.
- `/health` and `/slots` answered in 1 to 2 ms throughout a 41,409-token cold
  prompt, so a long prefill does not trip the health ladder.
- A repeated prompt reports `cached_tokens` in `usage`.
- Thinking: a stream carries the reasoning in `reasoning_content`, apart from
  the answer; see [thinking-models.md](thinking-models.md#strata).
- The CUDA image served under viiwork on three RTX A4000 (2026-10-04) at the
  model's full 262,144-token context: a 258,663-token cold prompt answered
  correctly in 88.5 s (about 2,900 tok/s prompt reading, about 60 tok/s
  decode), `/v1/status` answering within 15 ms throughout, and a prompt over
  the limit refused with a 400.

Known gaps, as of 2026-10-05:

- **Untested:** `layer_split` left to auto.
- **A stream cut short reads as complete.** Strata's server ends a streamed
  reply by closing the connection, so when a backend dies mid-reply the node
  cannot tell the early close from the end: the client's stream ends cleanly
  without a `[DONE]` line. A client that needs to know checks for `[DONE]`.

### Keeping conversations on an SSD (Strata)

Strata parks conversations in host RAM so that a client's next turn reads only
its new tokens. When that cache is full the oldest conversation leaves it, and
a restart empties it. Since 0.2.23 at the latest, Strata has a second tier on
disk: a conversation that leaves RAM is written there and read back when its
next turn arrives. It is upstream's own, so every Strata image has it, and it
finds a conversation by the prompt's text: the client sends no session header.
**viiwork keeps it off unless you ask for it** (since v2.20.0), because it
wears the drive. To turn it on, put its flags in `args` of the Strata JSON:

```json
 "--conversation-cache-mib", "65536",
 "--conversation-cache-slots", "32",
 "--conversation-spill-dir", "/scratch/strata-spill",
 "--conversation-spill-mib", "102400",
 "--conversation-spill-persist",
 "--conversation-spill-idle-s", "60"
```

| Flag | What it does | Strata's default |
|---|---|---|
| `--conversation-spill-dir` | the folder | `conversation-spill` beside the `packs` folder that `--pack` is in |
| `--conversation-spill-mib` | the most it may hold; `0` turns the tier off | the smaller of 32 GiB and a quarter of the free disk |
| `--conversation-spill-persist` | keep it across restarts | off: the folder is removed when the engine ends |
| `--conversation-spill-idle-s` | with `persist`: after this many seconds without a request, write what is only in RAM, one conversation at a time | 20 |

- **With any of these flags, the JSON decides.** Strata itself has it on
  without being asked, up to 32 GiB beside the weights when that folder is writable. When
  `args` has none of the flags, the node starts the backend with a copy of the
  JSON that adds `"--conversation-spill-mib", "0"`, and logs it; your file is
  not changed. Strata's own web page keeps its settings beside the file it was
  started with, so with the copy they last until the next start; write the
  line yourself to keep them. A node older than v2.20.0 makes no copy: there
  too, add the line yourself.
- **Name the folder.** Without `--conversation-spill-dir` it goes beside the
  weights, and a data folder mounted read-only gets no tier at all.
- **Keep the RAM cache large.** A conversation that does not fit in
  `--conversation-cache-mib` is written while the next request waits. With a
  4 GiB cache, a slow disk and 103k-token conversations (2.4 GB each), turns
  waited 15 to 33 s although the read itself took 2 to 4 s.
- **It wears the drive.** Every write is the whole conversation, not what
  changed: 4.2 GB at 237k tokens for Qwen3.8-Flash-Next at int8 KV.
  forge-black wrote about 26 GB in its first 80 minutes of logging, all of it
  idle writes. Use a drive with high write endurance, such as Optane, and leave
  it off on an ordinary SSD unless the time saved is worth the wear. Without
  `persist` it writes only what leaves RAM, which is less.
- **Give each model a folder of its own.** With `persist`, an engine removes
  the folders other models or settings left in it at start. A changed engine
  version or setting starts empty.
- **A restart keeps what was already written.** A stopping engine writes what
  is left for at most 12 s, so a few long conversations; the idle writes are
  what saves the rest.
- **One card per backend.** A layer-split backend does not use the tier.
- Mount the folder into the container and keep it private: the files are
  conversations ([security.md](security.md)).

The engine log says what it does: `SSD tier in ...` at start, then `spilled N
tokens to the SSD tier` and `read N tokens back from the SSD tier`.

Measured with Qwen3.8-Flash-Next IQ3_XXS, four slots, 2026-12-26. All answers
were right.

| | Read again | From the SSD |
|---|---:|---:|
| 26k tokens, next turn, one at a time (RTX 4090, WD SN700 on a busy host) | 10.9 s | 1.2-2.1 s, once 25.5 s behind a slow write |
| The same, after an engine restart (24k tokens) | about 11 s | 1.6-1.9 s |
| 26k tokens, four requests at once, 12 conversations | 22.6 s mean, partly reused | 6.6 s mean, 15.7 s longest |
| Loading alone, 103k tokens | 41 s | 2.0-4.3 s |

| Writing one conversation | WD SN700, host busy | Optane P4800X |
|---|---:|---:|
| 103k tokens (2.2-2.4 GB) | 11-33 s | 1.4 s |
| 237k tokens (4.2 GB) | not measured | 2.8 s |

Reading back from the Optane is not measured yet.

**With `kv_share`** the two work side by side, tested with `v0.2.44-kvx9`: the
tier keeps a host's own conversations, `kv_share` moves them between hosts. It
replaces `kv_share.local` for Strata. The session endpoints see only what is in
RAM: for a conversation that is only on disk, `held` answers 0 and `save` gets
a 409 until its next turn brings it back. A node saves 2 s after a turn, when
the conversation is still in RAM, so this rarely matters; when it does, the
other host reads the prompt cold.

### Sharing sessions between hosts (kv_share)

A client that sends `X-Session-Affinity` (or `X-Session-Id`) keeps its turns
on one host, where Strata's conversation cache holds the conversation. When
that host is full, the turn spills to the next one and pays a cold prefill:
41 s for 50k tokens on an RTX A4000, minutes at 200k on gfx906. With
`strata.kv_share`, the conversation follows the session:

```yaml
    strata:
      dir: /opt/strata/terminal                        # the kv-export image's (Strata 0.2) layout
      python: /opt/strata/terminal/python/bin/python3
      kv_share:
        group: flash        # the members that share; same model files and JSON
        min_tokens: 8192    # default: a shorter conversation is cheap to prefill
        max_gib: 32         # default: replicas this node holds
        # dir: ...          # default <state_dir>/kvshare/<model>; new or empty, never shared
```

- After a turn of 8192 tokens or more, the node that ran it asks its backend
  to save the session (`POST /slots/session?action=save`, about 0.7 s at 50k
  tokens, during which that backend's slots pause) and sends the file to one
  member: the first after itself in the session's rendezvous order, which is
  where the router spills the session, or the session's home when the turn
  ran on the spill host. Only what changed travels: about 240 MB of a 1 GB
  file per 50k-token turn (0.6 s at 10 Gbit/s, 2.3 s at 1 Gbit/s). A save
  waits 2 s after its turn and is dropped when the session's next turn
  starts first.
- Before a session's turn runs on a backend, the node imports the replica it
  holds into that backend's conversation cache (`POST
  /slots/0?action=import`, about 1.5 s at 50k tokens, on the turn's clock),
  once per replica and backend launch unless the engine has since evicted
  it (below). Strata resumes from it only if the
  prompt matches, so a stale or foreign replica costs the import and nothing
  else, and a failed import serves the turn cold.
- Replicas travel on the API port (`/v1/kvshare/manifest` and `/put`) and are
  accepted only from members, under the same rule as a forward: a signature
  in a secured mesh, the member's own address in an open one. A replica is a
  conversation's prompt.
- Routing knows where a session's state is. The entry node remembers which
  host ran each session's last turn and prices that host, and the member
  holding its replica, by what resuming costs there rather than by a full
  prefill: the replica host at its measured import time per 1000 tokens. So
  when the session's host is full, the turn goes to the replica host even if
  another host is faster at a cold prefill. This holds for turns that enter
  through the same node; a session that enters elsewhere routes as without
  kv_share.
- `/v1/capacity` publishes the model's group as `kv_share_group` and the
  measured import cost as `kv_share_import_ms_per_1k`, and `/v1/status`
  counts pushes, puts and imports under `kv_share`.

Requirements: a janit/Strata kv-export build, which nothing checks, so on
another build no session is shared and nothing says so (upstream Strata plus the session save, import and delta endpoints, which
upstream lacks; `v0.2.44-kvx9` on Strata 0.2.44 is current (`v0.2.42-kvx8` before it), and `v0.2.6-kvx2`
the oldest that lets the node re-import an evicted copy reliably). Refused at start when
unmet: `"slot_save_path"` in the JSON at a path the
node reads and writes (in the Docker image the node and the engine share the
container, so it is the same path), a conversation cache (on by default
since Strata 0.2; an explicit `--conversation-cache-mib` of 0 in `args` is
refused), and one card per backend (Strata saves no layer-split session). Keep
`slot_save_path` on disk, not tmpfs: Strata writes it with O_DIRECT, and
tmpfs was slower (1.12 s against 0.68 s). Members of a group must load the
same model files with the same JSON: Strata checks both fingerprints and
refuses anything else on import.

**Qwen4-35B-A3B shares sessions from `v0.2.28-kvx4`** (`v0.2.44-kvx9` today). Its engine is a shape
engine (`-DSTRATA_GEOMETRY=q4_lite`), which upstream ships only as the signed
`strata-q4-lite` package, built from the unpatched tree: that package has no
session endpoints, so a Qwen4 model on it shares nothing. The fork builds the
patched tree a second time for the shape:

```sh
./build.sh v0.2.44 --build-arg BUILD_HY4=0 --shape q4_lite --tag strata-cuda:v0.2.44-kvx9   # janit/Strata, branch kvx
```

(`BUILD_HY4=0` because the Hy4 engine of 0.2.44 does not compile for sm_86, 89
and 120: ptxas refuses two kernels that ask for more shared memory than a
block may have. The fork's image therefore has no Hy4 engine; upstream's does.)

and the image carries it beside the default engine, so the Qwen4 JSON names
the image's own package. At 0.2.44 the fork's package is named 0.1.96 and the
feed's 0.1.94 (at 0.2.42 both were 0.1.94); only the fork's image saves
sessions.

```json
 "exe": "/opt/strata/components/shapes/q4_lite/engine/0.1.96-linux-x86_64-cuda-cuda13/strata",
 "lib_dirs": ["/opt/strata/components/shapes/q4_lite/engine/0.1.96-linux-x86_64-cuda-cuda13"],
 "slot_save_path": "/k/sessions"
```

The engine version is part of Strata's fingerprint, so every host of a group
runs the same image, and a group that moves from the feed's engine starts
empty. Measured on the two RTX 5090 hosts (2026-12-05, group `qwen4-5090`,
1 GbE between them): a 45,000-token session's replica is 640 MB (the KV of
the 10 full-attention layers, the GatedDeltaNet state, PLE and tails); the
spill host imported it and served the next turn with 44,996 of its 45,036
prompt tokens from the copy, and publishes an import cost of 40 ms per 1000
tokens, against 110 ms per 1000 for a cold read on an idle card and several
times that beside other prefills.

**The fork's image has the 0.2 layout** of the CUDA image (the table under
[Strata](#strata-one-moe-family-across-several-cards)), with its own engine package: the JSON's `"exe"` is
`/opt/strata/components/engine/0.1.96-linux-x86_64-cuda-cuda13/strata` on
`v0.2.44-kvx9` (`0.1.94` on `v0.2.42-kvx8`, `0.1.87` on `v0.2.36-kvx7`, `0.1.77` on `v0.2.29-kvx5`, `0.1.75.0` on `v0.2.28-kvx4`, `0.1.51` on `v0.2.6-kvx1` to `-kvx2`, `0.1.48.1` on the older `v0.2.3.1-kvx1`), and `"lib_dirs"`
names that same directory (its `libcublas`, `libcudart` and
`libstrata_kq`). forge-white (one RTX 5090) has served this way since
v2.11.0-beta1, and forge-black beside it since 2026-10-25.

**Measured between those two hosts** (12-16 coding-agent sessions
on 8 slots, 90 minutes per run): 93-97% of host switches resumed warm and
1-2% cold, over 1 GbE as over 10 GbE. A copy took 3.2 s at 1 GbE and under
a second at 10 GbE, which moved only 2-3 points of switches from partly warm
to warm. What mattered was the conversation cache: at 16 GiB / 8
conversations Strata evicted imported copies before their session came
back (17% cold); at 64 GiB / 32, under 2%.

**`v0.2.44-kvx9` on a second engine process** (one RTX 4090, 2026-12-26,
Qwen3.8-Flash-Next, a 26k-token conversation): saved in 1.9 s (632 MB),
imported by a fresh process with an empty cache in 0.9-1.1 s, and its next turn
answered in 0.4 s with 25,947 of 25,970 tokens reused, against 10.6 s cold.
Both processes ran on one host one after the other, so the network path of this
version is not tested yet.

**An evicted copy is imported again** (v2.11.1). The conversation cache
evicts oldest first and does not say which conversation went, so a node
cannot assume that a copy it imported earlier is still there. When a session
comes back to a backend with the copy that backend was already given, the
node asks Strata how much it still holds of the conversation that starts with
the copy's resume point (its deepest checkpoint's tokens) (`POST /slots/session?action=held`, in janit/Strata
`v0.2.6-kvx2` and later; `v0.2.6-kvx1` asks about the session's latest
branch on that host, which after a compaction elsewhere is the wrong one)
and imports again when that is less than the copy. With an older fork build
the question gets a 400, and the node imports each copy once as before; in
the measured runs that was most of the remaining avoidable cold switches.

**Where the files go.** `kv_share.dir` (the replicas a host holds for its
peers) and the JSON's `slot_save_path` (the engine's own saves, and the file
an import reads) are a cache: a lost or damaged file costs one cold prefill,
never a wrong answer, so what matters is write endurance and speed, not
durability. Every turn of a long session writes about 240 MB on the host
that ran it and about as much on the host that receives it, and an import
writes the whole file (about 1 GB at 50k tokens) before the engine reads it;
a save pauses the backend's slots while it runs. Put both on a drive of their
own, Optane where there is one, rather than on the root disk or the one the
weights are read from. Size them at about 1 GB per 50k-token conversation
each (`max_gib` bounds `kv_share.dir`, default 32). Mount the drive at the
same path on every host of a group, so one JSON, and with it one
`slot_save_path`, serves them all.

## Qwen4-35B-A3B

[Qwen4-35B-A3B](https://huggingface.co/Qwen/Qwen4-35B-A3B) is a sparse MoE:
35B parameters with 3B active per token (256 experts, eight routed and one
shared), a 20B n-gram embedding table, and a 1,048,576-token native context.
Its 40 layers are 30 Gated DeltaNet and 10 sparse-attention (QSA) layers, so
the KV cache is small: about 20 KB per token at f16, 5 GB for 262,144 tokens.
The GGUF architecture is `qwen4exp`, the same as Qwen3.8-Flash-Next's, at a
smaller shape. The unsloth `UD-Q4_K_XL` quant is 36.2 GB in two shards; the
second shard is the n-gram table alone (10.7 GiB, IQ4_NL).

| Engine | Runs it | How |
|---|---|---|
| `llamacpp` | yes, b12969 or later | source/Mac pin b13793; prebuilt server images b13741 |
| `strata` | yes, since Strata 0.2.26 | the release's `q4_lite` engine: `/opt/strata/build-906-q4` (gfx906), the `q4_lite` shape package (CUDA) |
| `freetoken` | no | not in a release (FreeToken PRs #980 and #981 are open) |
| `vllm` | not in the pinned image | upstream publishes a separate `vllm/vllm-openai:qwen4` image |

Thinking is on by default and has four levels, chosen per request with
`reasoning_effort`: `off`, `low`, `high` and `xhigh`. Both engines take it and
return the reasoning in `reasoning_content`; see
[thinking-models.md](thinking-models.md#qwen4-35b-a3b).

### Measured

The UD-Q4_K_XL quant, one slot of 262,144 tokens unless a row says otherwise,
2026-12-04. Long prompts are random words with one code in them at a random
depth; no prompt repeated one the server had already read. Where two runs
differed, the table gives both. Every one of them, up to
255,903 tokens, was answered correctly on every engine and host. "Decode" is a
free-text reply; a reply that copies from the prompt decodes faster under
Strata's lookup drafting, marked "copy".

| | llama.cpp, RTX 5090 | Strata, RTX 5090 | llama.cpp, 2x RTX 4090 | llama.cpp, 2x Radeon VII | Strata, 2x Radeon VII |
|---|---:|---:|---:|---:|---:|
| Decode tok/s, short prompt | 192 | **246** | 130 | 33 | 47 |
| Read tok/s at 27k | **9,210** | 4,177–8,312 | 7,889 | 712 | 352–441 |
| Read tok/s at 109k | **8,822** | 7,808 | 7,488 | 621 | 515 |
| Read tok/s at 255k | **7,758** | 7,217 | 6,753 | 535 (at 213k) | 513 |
| Time to first token at 255k | 33 s | 36 s | 38 s | 399 s (at 213k) | 500 s |
| Decode tok/s after a 255k prompt | 109 | **358** (copy) | 85 | 20 (at 213k) | 66 (copy) |
| VRAM | 30.3 GB | 30.0 GB | — | — | — |
| Load | 10 s | 45 s | — | 14 min | 19 min |

The Radeon VII loads read the weights from a USB disk. Hosts: the RTX 5090
is 32 GB on an EPYC 7B12; the Radeon VIIs are a ten-card mining board with a 4-core EPYC 3151
whose PCIe links are slow whatever `lspci` reports. llama.cpp is b12973 with
`-fa on`, f16 KV and `--cache-ram 0`; on gfx906 it was built against ROCm
7.14, the base both gfx906 images use since v2.14.0 (llama.cpp needs ROCm 6.3
or newer since b12414). Strata is PR #7774 at
bd90b8c with `--spec 2` (lookup drafting, no MTP layer), f16 KV on the 5090 and int8 KV on
gfx906.

More slots:

- **llama.cpp, 2x RTX 4090:** two slots of 262,144 at f16 KV, or four at
  `-ctk q8_0 -ctv q8_0`; four at f16 do not fit. Two short requests at once
  decode 117 tok/s together, four 123. A slot reading a 120k prompt holds the
  other slot's decode to about 18 tok/s while it reads.
- **llama.cpp, RTX 5090:** one slot of 262,144 at f16. Two at q8_0 KV ran out
  of memory at load.
- **Strata, RTX 5090:** four slots of 262,144 at int8 KV, in 31.3 GB. Four short
  requests decode 174 tok/s together. Strata reads one prompt at a time, so four
  64k prompts arriving together are answered 16 to 40 s later.
- **MTP under llama.cpp did not help:** with the MTP layer
  (`--spec-type draft-mtp`, `--spec-draft-n-max` 2 or 3, one slot) a 4090 pair
  decoded 103 to 105 tok/s against 130 without it.

On the Radeon VIIs two cards per backend beat three: three read a 27k prompt
at 447 to 454 tok/s whatever the batch size, two at 697 to 712, and which two
cards made no difference. Moving the n-gram table onto a card
(`-ot per_layer_token_embd=ROCm2`) changed nothing; llama.cpp keeps it in host
memory by default and looks rows up there.

**Which to run.** On a 32 GB NVIDIA card, Strata decodes fastest and fits four
full-length slots; llama.cpp reads long prompts about 10% faster and loads in
seconds. On gfx906, Strata decodes about 40% faster, reads a short prompt
slower and a 250k one as fast, and loads somewhat slower.

### Serving it with llama.cpp

Point `path` at the first shard; llama.cpp finds the second beside it.

```yaml
- name: qwen4-35b-a3b
  engine: llamacpp
  path: /models/Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf
  gpus: [0]
  context: 262144          # per slot
  parallel: 1
  args: ["--cache-ram", "0"]
```

### Serving it with Strata

Strata loads it since 0.2.26, from a separate engine compiled for the model's
shape (`-DSTRATA_GEOMETRY=q4_lite`; upstream ships it as the `strata-q4-lite`
package). Both Strata images carry it beside the release engine, and the
server, `/opt/strata/terminal`, is the same for every model:

| | `viiwork-strata` (gfx906) | `viiwork-strata-cuda` |
|---|---|---|
| JSON `"exe"` | `/opt/strata/build-906-q4/strata` | `/opt/strata/components/shapes/q4_lite/engine/0.1.94-linux-x86_64-cuda-cuda13/strata` |
| JSON `"lib_dirs"` | `[]` | that engine directory |

A CUDA host in a kv_share group runs the fork's image instead, whose q4_lite
engine (`0.1.96` at 0.2.44) saves sessions; the gfx906 image applies the same
patch since v2.18.1, so its `build-906-q4` engine saves sessions too ([Sharing sessions between
hosts](#sharing-sessions-between-hosts-kv_share)).

viiwork v2.14.0 built Niko1221/Strata#7774 into `/opt/strata-qwen4` for this;
that tree is gone, and a JSON naming it must move to the paths above.

The engine reads a prepared copy of the model. Make it once per model with the
release's tools, run in the image from `/opt/strata/terminal/tools` (the
gfx906 image's `python3`, or the CUDA image's
`/opt/strata/terminal/python/bin/python3`):

```sh
python3 qwen4_split_gguf.py --gguf Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf \
    --out qwen4-trunk40.gguf
python3 iq_pack.py --gguf qwen4-trunk40.gguf --out pack-trunk40 --compat-bf16
python3 -c 'import sys, make_profile as m; m.N_LAYER = 40;
sys.argv = ["make_profile.py", "--no-base", "--n-expert", "256",
            "--out", "expert-profile-40.bin"]; m.main()'
```

The profile script's layer count is fixed at Flash-Next's 48, hence the
override; the engine refuses a 48-layer profile at load ("is 48x256 but this
model is 40x256"). A copy prepared with the PR's tools loads unchanged.

The JSON (`models[].path`), for the gfx906 image:

```json
{
 "exe": "/opt/strata/build-906-q4/strata",
 "args": ["--pack", "/models/qwen4/pack-trunk40",
          "--native", "/models/qwen4/qwen4-trunk40.gguf",
          "--native-dense-gguf", "/models/qwen4/qwen4-trunk40.gguf",
          "--ple-gguf", "/models/qwen4/Qwen4-35B-A3B-UD-Q4_K_XL-00002-of-00002.gguf",
          "--expert-profile", "/models/qwen4/expert-profile-40.bin",
          "--expert-cache", "auto", "--mmap-experts",
          "--prefill", "4096", "--spec", "2",
          "--max-context", "262144", "--kv", "int8",
          "--conversation-cache-mib", "4096",
          "--vram-reserve-mib", "600", "--pcie-frac", "0"],
 "cwd": "/opt/strata/terminal",
 "tokenizer": "/models/qwen4/pack-trunk40/tokenizer",
 "model_name": "qwen4-35b-a3b",
 "parallel": 1,
 "lib_dirs": []
}
```

and the model:

```yaml
- name: qwen4-35b-a3b
  engine: strata
  path: /models/qwen4/strata-qwen4.json
  gpus: [0, 1, 2, 3, 4, 5]
  gpus_per_backend: 2       # three backends, one slot each (below)
  context: 262144
  parallel: 1
  startup_timeout: 45m
  env: {STRATA_ARENA_MMAP: "1"}
  strata:
    dir: /opt/strata/terminal
```

On the CUDA image the JSON's `"exe"` and `"lib_dirs"` are the table's, and the
model's block adds `python: /opt/strata/terminal/python/bin/python3`, and
`"parallel": 4` (with `models[].parallel: 4`) fits on a 32 GB card at int8 KV;
`"--kv", "fp16"` gives one slot. `--pcie-frac 0` and `STRATA_ARENA_MMAP` are for
AMD only. Slots are the
JSON's `"parallel"`, which must equal `models[].parallel`; the node passes no
slot count of its own.

**Several backends on one host need `--mmap-experts`.** Without it each
backend builds its own copy of the experts in host RAM: on gb3 (62 GB) one
two-card backend held 22 GB of it after loading, and the second ran the host
down to 4 GB free while it loaded. With it the experts are read from the GGUF
in place, through the page cache all backends share (2 GB per backend after
loading). The n-gram table (`--ple-gguf`, 11 GB) is locked in RAM and shared
the same way. Each backend also parks conversations in host RAM, up to 8 GiB
by default; `--conversation-cache-mib` caps it per backend. What leaves that
cache can go to disk instead of being dropped
([Keeping conversations on an SSD](#keeping-conversations-on-an-ssd-strata)),
on a backend with one card.

Served under nodes on 2026-12-05 (Strata 0.2.28, the files prepared with the
PR's tools):

- **RTX 5090** (forge-white and forge-black, the CUDA image, four slots of
  262,144 at int8 KV, 31.4 GB): healthy about a minute after start; four
  requests at once decode **356 tok/s** together, against 174–182 for the PR
  build on the same card; a 169,782-token prompt is read at 9,000 tok/s and
  its needle found, a 50,970-token one at 8,100 tok/s.
- **Radeon VII pairs** (gb3, the gfx906 image): **one slot per backend.**
  A request decodes 46–56 tok/s with every expert in VRAM. At two slots per
  backend the experts fit only just (99.7% hit) and the batch path faulted a
  card (`sq_intr`, queue preemption failed; the engine aborted and the card
  stayed wedged until a cold power-off). At three and four slots the second
  slot's KV pushes experts out of VRAM (97% hit); a missed expert runs on the
  host CPU, and on gb3's four cores a request fell to 7–15 tok/s and a prompt
  to about 90 tok/s. Each two-card backend took 10–15 minutes to load from a
  USB disk, one at a time.

What the engine needs that is easy to miss:

- **`--spec 2` or more, `--native` and `--prefill`.** Without them the engine
  refuses the pack and exits with status 2.
- **The engine is compiled for one model shape**, so the `q4_lite` binary
  serves Qwen4-35B-A3B only, and the release binary cannot.

## Basalt and colibri: MoE engines for one card

Two engines added in v2.20.0, each a different answer to "a mixture of
experts bigger than the card":

- **`basalt`** runs `basalt serve` ([jesdga95/basalt](https://github.com/jesdga95/basalt)),
  a C++/CUDA engine for **NVIDIA Blackwell only** (sm_120/121; an Ada card
  cannot be one of a backend's cards). `path` is a `.basalt` pack, one file
  with the weights, tokenizer, template, drafter and vision projector,
  published per model (Hugging Face `jesdga/*-Basalt`), not a GGUF. Experts
  that do not fit on the card live in host RAM. The image pins v0.12.0 and
  builds the Qwen4 and Mistral 5 shapes (`make docker-basalt`).
- **`colibri`** runs `coli serve` ([JustVugg/colibri](https://github.com/JustVugg/colibri)),
  a C engine that keeps hot experts on the card, warm ones in RAM and cold
  ones on disk. It runs on CUDA, on gfx906 through HIP, or on the CPU.
  `path` is a colibri model directory written by `coli import` next to a
  published GGUF. It serves one prompt at a time: keep `parallel: 1`.

Configuration is in `viiwork.yaml.example`. Neither has a published image:
`make docker-basalt`, `make docker-colibri` (gfx906) and
`make docker-colibri-cuda` build them.

### Measured on one RTX 5090

Single stream, 2026-12-18 and 2026-12-21 (Basalt v0.10.0), forge-black:

| model, engine | decode tok/s | prefill 32k / 64k / ~100k tok/s | TTFT ~100k |
|---|---|---|---|
| Qwen4-35B-A3B NVFP4, Basalt v0.10.0 | 440-1,015 | 32,115 / 35,860 / 34,383 | 2.5 s |
| Qwen4-35B-A3B, Strata | 248 | 10,626 / 10,472 / 10,348 | 8.3 s |
| Qwen4-35B-A3B, colibri | 90-117 | 3,113 / 3,053 / 2,928 | 29.1 s |
| Qwen3.8-Flash-Next UD-IQ3_XXS, Basalt v0.10.0 | 235 | 6,707 / 10,254 / 10,399 | 8.2 s |
| Qwen3.8-Flash-Next UD-IQ3_XXS, Strata | 182 | 3,533 / 3,524 / – | – |
| Mistral 5 Nano MXFP4, Basalt v0.10.0 | 235-317 | 12,572 / 12,538 / 12,718 | 7.6 s |
| Mistral 5 Nano Q8_0-MXFP4, chonk.cpp v1.2.2 (llama.cpp fork, outside viiwork) | 114-164 | ~2,700-3,200 | ~35 s |

Every needle was found on every row. On the fu-todo agent bench (four
coding sessions building and testing a small app each, 75 minutes),
**Basalt Qwen4 finished 65 apps, 64 of them with every hidden test
passing**, against 19 for Strata Qwen4 on the same card, and on a host
loaded by unrelated builds. Mistral 5 Nano passed every hidden test on every
app it finished, under both Basalt and chonk.cpp, at about four times the
pace on Basalt.

colibri was slower than every incumbent on both an RTX 5090 and an RTX 4070
Super, and its tool calls were unreliable on the 5090 (50-80% well formed;
10/10 on the 4070). Its case is hardware the others do not run on.

## Muse Glimmer 1.5 30B on one RTX 4090

Measured 2026-12-26 on grizzly, one engine at a time, `reasoning_effort: low`,
131,072 tokens of context, with the model's dflash helper. The file is
Unsloth's UD-Q4_K_XL (15.7 GB) unless noted. Tokens per second:

| Engine | New code | File edit | Reading 20k | Four at once, total |
|---|---|---|---|---|
| Strata 0.2.44, ISTA IQ3_S (13.4 GB) | 173-184 | 368 | 4,120 | 200 (`--parallel 4`) |
| Strata 0.2.44 | 165-180 | 291 | 3,876 | 179 (`--parallel 4`) |
| chonk.cpp v2.4.2 | 131-135 | 164 | 3,239 | 297 |
| chonk.cpp v2.4.2, `--spec-draft-n-max 8` | 147-172 | 291 | 3,241 | crashed |
| llama.cpp b13709 | 125-127 | 154 | 3,279 | 270 |
| llama.cpp b13709, `--spec-draft-n-max 8` | 139-161 | 266 | 3,283 | 255 |
| llama.cpp b13709, no helper | 55 | 55 | 3,385 | 182 |

Every engine edited the file correctly, made a correct tool call and, unless it
crashed first, solved 6 of 6 coding problems. The Strata rows' first three
columns are with `--parallel 1`; `--parallel 4` reads prompts at about 2,400.
At 20k tokens of random words llama.cpp and chonk.cpp thought in circles until
the 4,000-token limit instead of answering; both answered the same question
at 100k. Strata caps thinking and answered at 20k. Basalt has a Glimmer pack but
needs a Blackwell card.

## Mistral 5 Nano on Radeon VII

Measured 2026-12-26 on gb5: Q8_0-MXFP4 (53 GB), llama.cpp b13709 built for
gfx906, five cards, MTP helper (`--spec-type draft-mtp`, n-max 2), 2 slots of
262,144. New code 34 tok/s, file edit 46, a 9k prompt at 333, four at once 39 in
total. Use `-ub 512`: with 2048 the first load at this context died. A
60k-token prompt took 5 minutes (199 tok/s) and its needle was found. A
200k-token prompt did not finish in 25 minutes (about 80 tok/s past 100k), so
the full context is configured but not usable in practice. chonk.cpp v2.4.2's
Vulkan build ran the same model at 6-18 tok/s.

## Models from viiwork-parrot

A model can name a viiwork-parrot catalog id instead of a file:

```yaml
models:
  - name: Qwen3.8-27B
    engine: llamacpp
    source: viiwork-parrot:qwen3.8-27b-q4kxl
    gpus: [0, 1]
    context: 49152
```

At start the node asks the host's viiwork-parrot (`POST /ensure` on
`viiwork_parrot.api`, default `127.0.0.1:7950`) for the model and runs the
engine on the path it returns. viiwork-parrot downloads it if needed, checks
every sha256 and seeds it; viiwork keeps no copy of its own.

- Set `path` or `source`, never both.
- While viiwork-parrot fetches, the model's backends are `starting` with phase
  `fetching`, and the node logs progress every 10%. A download does not count
  against `startup_timeout`, and it does not hold up any other model's load.
- If viiwork-parrot is not running yet, the node waits for it (retrying up to
  once a minute) — start order does not matter.
- If viiwork-parrot refuses (unknown id, not available on this host, a failed
  verification, no disk space), the model's backends are dead with its message.
  Fix the cause and restart the node or change the model and send SIGHUP.
- **Paths must match.** viiwork-parrot answers with host paths. In a container,
  mount its data directory at the same path (for example
  `/srv/viiwork-parrot:/srv/viiwork-parrot:ro`); the node checks the path
  exists and says so if it does not.
- A folder model (a safetensors directory) needs an engine that takes a
  directory — vllm or freetoken. llamacpp refuses a directory.
- `viiwork-accept config` checks a sourced model read-only through
  viiwork-parrot's `GET /status`.

## Tuning rules measured on gfx906

Each of these cost a bring-up to learn. They are specific to gfx906 where
they say so; the reasoning generalises further than the numbers do.

> **Build note.** Hybrid-attention models (Qwen3.5-A3B, Qwen3.6/3.8, Laguna, anything using DeltaNet / linear attention) need an upstream-current `llama.cpp` — build a fresh image from `docker/Dockerfile.rocm`.
>
> Same-week architectures can need more than "current master" — they can need an *unmerged* one. Check `general.architecture` in the GGUF before planning a bring-up: if `llama-server` answers `unknown model architecture: 'X'`, no flag will fix it and the only path is a build from whichever PR adds `X` (Qwen3.8-Flash-Next needed PR #27742 from `unslothai/llama.cpp`; master rejected it outright). Pin the PR head in a dedicated `docker/test/Dockerfile.<model>-test` rather than tracking `master`, and re-pin to a release tag once it merges.

> **Quant choice on gfx906: take the highest quant that fits.** Measured on
> Qwen3.8-27B, Q6_K costs **0 tok/s** against Q4 despite reading 28% more bytes
> per token. This hardware is kernel-bound, not bandwidth-bound, and higher
> quants trade bytes for dequant ALU work — the two cancel. The usual
> "drop a quant level for speed" instinct is wrong here; drop one only to fit
> VRAM or buy context. One exception: archs whose tensor columns are not
> divisible by 256 (e.g. `nemotron_h_moe`) silently fall back to non-K types,
> where Q6_K becomes q8_0 and is pure loss — check before assuming.

> **Split mode must stay `layer`.** Measured 2026-08-15: `--split-mode row` is
> refused outright by the ROCm backend ("does not support split buffers"), and
> `--split-mode tensor` loads but runs ~9× slower on prefill while using *more*
> VRAM. Layer split runs a group's cards strictly sequentially — one card
> computes at a time — so **extra GPUs in a group buy VRAM and context, never
> throughput**. For throughput, run more backends, not wider ones.

> **Size `startup_timeout` from your cold-load time.** `llama-server` answers
> `/health` with 503 *"Loading model"* for the whole time it is reading tensors.
> A starting backend waits for that patiently, but only for the model's
> `startup_timeout` (10 minutes by default for llama.cpp), after which the node
> gives up and respawns it. Measured 2026-08-27: a 104 GB model on USB loaded at
> ~30 MB/s (~60 min), and a restart minutes from ready discarded 78 GB already
> placed in VRAM. Rule of thumb: `model_bytes / observed_read_bytes_per_sec`,
> then double it.

> **A single tensor larger than one card is a hard wall, not a tuning problem.**
> Layer split assigns whole *layers* to cards and `-ot` assigns a whole *tensor*
> to one device — neither can spread one oversized tensor, and `--split-mode row`
> (which would) is refused by this ROCm backend. So any model carrying a
> monolithic tensor above **16.37 GB** must keep it in host RAM here, no matter
> how many GPUs you own. When that tensor is on the per-token path the model
> becomes single-core CPU-bound and the GPUs idle. Qwen3.8-Flash-Next is the
> worked example below: a 26.82 GB n-gram embedding, unchanged across every
> published quant. Check the largest tensor before assuming VRAM total is what
> matters — total capacity is necessary, not sufficient.

> **Gemma 4 quant: prefer QAT.** Gemma 4 ships [quantization-aware-trained Q4 checkpoints](https://blog.google/innovation-and-ai/technology/developers-tools/quantization-aware-training-gemma-4/) — int4 weights at near-bf16 quality and ~3× less memory than fp16. `scripts/download-gemma4-31b.sh` defaults to these. Two gotchas, both verified on gfx906: (1) Google's own day-one GGUFs are broken (garbage detokenization / leaked special tokens) — use Unsloth's clean requants (`unsloth/gemma-4-*-it-qat-GGUF`) and a current `llama.cpp` (`viiwork:latest`, b10437+); (2) Gemma 4 is a *thinking* model — for prose/direct output, disable thinking server-side with `args: ["--jinja", "--chat-template-kwargs", "{\"enable_thinking\": false}"]` (`--reasoning-budget 0` does not take on this template).

## Validated production deployments

These layouts have stress-test data behind them. The numbers were measured
under viiwork 1.x, one instance per model; the snippets below are the same
layouts as `models:` entries for the machine's one `viiwork.yaml`
([migrating-to-v2.md](migrating-to-v2.md) has the rules they follow — above
all, `context` is **per slot**).

**General all-rounder pick: `gpt-oss-120b` on 2× TS=5.** If you have 10 GPUs and want a single deploy that's both fast (≥40 tok/s single-stream) and high quality across coding, prose, translation, and reasoning, run the entry below. The 117B / 5.1B-active MoE is large enough to be smart and sparse enough to be quick on this hardware. Set `Reasoning: low` for snappy chat, `high` for harder problems.

```yaml
models:
  - name: gpt-oss-120b
    engine: llamacpp
    path: /models/openai_gpt-oss-120b-MXFP4_MOE-00001-of-00002.gguf
    gpus: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
    gpus_per_backend: 5      # two backends, each layer-split across five cards
    context: 16384           # per slot
    parallel: 1
```

| Model | Quant | Mode | Measured |
|---|---|---|---|
| **gpt-oss-120b (MoE, 5.1B active)** — *all-rounder* | MXFP4_MOE (native) | 2× TS=5 (10 GPUs) | **41 tok/s** single-stream, **73 tok/s** aggregate at conc=4 (5-min sustained, 120/120 success). Per-request decode held flat under load (40.9 → 40.3 tok/s). Latency p50/p95: 4.9 / 6.7 s single, 10.2 / 12.2 s at conc=4. Reasoning-enabled (harmony format) — set `Reasoning: low/medium/high`. |
| Gemma-4-26B-A4B-IT (MoE, 4B active) | UD-Q3_K_XL + KV-q4 | replica × 5 | **142 tok/s** aggregate at conc=10 (5.5h KV bench, 0 fail). KV-q4 vs fp16 is +9.2% throughput, -2 GB VRAM, 7/7 functional eval matches baseline. Highest aggregate throughput on this hardware. *Quant note: the QAT Q4 checkpoint (`unsloth/gemma-4-26B-A4B-it-qat-GGUF`, UD-Q4_K_XL, ~14.2 GB) is the quality-first choice but is tight for replica×5 on 16 GB — Q3_K_XL remains the measured throughput config until QAT is benched on this fleet.* |
| Qwen3.6-27B (dense hybrid) | Q4_K_M | 5× pair tensor-split (`gpus_per_backend: 2`) | **76 tok/s** aggregate at conc=10 across all 10 GPUs (15-min stress, 0 fail). Single-pair single-stream: 16.9 tok/s. |
| Qwen3.8-27B (dense hybrid) — *supersedes 3.6* | Q6_K | TS=2 pair | ~15 tok/s single-stream, **the same as 3.6 at Q4** — this is a quality and VRAM upgrade, not a speed one. 1.4 GB lighter than 3.6 and ships MTP weights embedded. Context ceiling is **98304, not 131072**: MTP allocates a *second* KV cache that also scales with context, and 131072 OOMs at `common_speculative_init_result`. Prefill 176 tok/s at `-ub 512`. |
| Qwen3.5-35B-A3B (MoE hybrid, 3B active) | Q3_K_M + KV-q4 | replica per GPU | **40.7 tok/s** sustained at conc=9 (15-min stress, 0 fail). 2.8× faster than Q4_K_M because weights fit fully in VRAM. |
| Gemma-4-31B-IT (33B dense) | QAT UD-Q4_K_XL | TS=2 single backend | ~17.3 GB across 2 GPUs (down from ~21.5 GB at the old Q5_K_S, same prose quality); used as the prose generator in the localization pipeline. Run with `--jinja --chat-template-kwargs '{"enable_thinking": false}'` for direct output; the entry is below the table. |
| EuroLLM-22B-Instruct-2512 | Q5_K_M | TS=2 single backend | ~16 GB across 2 GPUs; purpose-trained on 24 EU languages + Norwegian / Icelandic / Russian — the translator step in the localization pipeline. |
| Laguna-XS-2.1 (MoE, 33B / ~2.8B active) — *evaluated, since displaced* | Q4_K_M | 5× TS=2 (10 GPUs) | 36.3 tok/s single-stream per backend; **113 tok/s aggregate** at conc=5. That is 3.1× single-stream, not 5× — the reference host has 4 CPU cores for 5 backends and viiwork warns about the oversubscription at startup. VRAM 14.6/13.2 GB per pair at 128K. TS=2 is mandatory: 20.3 GB does not fit one 16 GB card. |
| Laguna-S-2.1 (MoE, 118B / 8.1B active) — *evaluated, not retained* | unsloth UD-Q6_K (97.9 GB) | TS=10 (whole host) | 20.8 tok/s decode, 176 tok/s prefill. Beat its own projection on decode but **prefill is the weak side**: ~3.4 TFLOPS effective, 2.9× less FLOP-efficient per token than a dense 27B, because top-10-of-256 routing at `-ub 512` leaves each expert ~20 tokens of work. A cold 256K fill costs ~72 min, so the advertised context is real in VRAM and unaffordable in wall-clock. Replaced by the XS fleet above after use. |
| Granite-4.2-8B | Q4_K_M | single-GPU replica × N | ~5 GB weights, generous KV headroom for 16k context. Run with `-fa on`. IBM's enterprise/utility model — strong instruction following, function/tool calling, RAG / structured-output workflows, multilingual; well-suited to back-office automation, doc Q&A, and embedding into agentic loops where you want a small, predictable, English-leaning helper next to a heavier reasoning model on the mesh. |

Gemma-4-31B-IT as the pipeline's prose generator, with thinking off:

```yaml
models:
  - name: gemma-4-31b-it
    engine: llamacpp
    path: /models/gemma-4-31B-it-qat-UD-Q4_K_XL.gguf
    gpus: [0, 1]
    gpus_per_backend: 2      # one backend across both cards
    context: 16384           # per slot
    parallel: 1
    args: ["--jinja", "--chat-template-kwargs", '{"enable_thinking": false}']
```

## Bring-ups in progress

Not production rows yet — recorded so the next attempt does not rediscover the
same walls.

| Model | State | What is known |
|---|---|---|
| Soofi-S-30B-A3B (hybrid Mamba-2 / MoE) | **Blocked** on HuggingFace manual approval | A TS=2 layout on two cards was drafted but never checked in. The GGUF declares `general.architecture = nemotron_h_moe`, **not** "soofi" — it reuses an existing arch, so no llama.cpp bump is needed; do not grep binaries for "soofi". Quant choice inverts the rule above: columns (2688/1856/3712) are not divisible by 256, so every K-quant falls back — Q6_K becomes q8_0 (~32 GB, no quality gain) and Q5_K_M becomes q5_1 (~25 GB, the pick). No community requant exists to route around the gate, and self-converting is blocked because the base repo is gated too. |
| Qwen3.8-Flash-Next (125B total / 6B active, GDN + QSA hybrid) | **Under llama.cpp: runs, but loses to the 27B**, not retained there; served through [Strata](#strata-one-moe-family-across-several-cards) | Loads and serves correctly across all 10 GPUs, and is *slower than Qwen3.8-27B on two*: 8.7 / 16.0 / 20.4 tok/s at conc 1 / 2 / 4 against the 27B's 10.2 / 18.6 / 27.0. The cause is structural, not tuning. `general.architecture = qwen4exp`, which upstream master rejects outright (`unknown model architecture`); support is only in the still-open PR #27742 from `unslothai/llama.cpp` (branch `qwen4exp/qwen3.8-flash-next`). The blocker is `per_layer_token_embd.weight`: **26.82 GB as one indivisible IQ4_NL tensor** (51.2B elements — the n-gram table). A Radeon VII holds 16.37 GB and `-ot` assigns a whole tensor to one device, so it can never be GPU-resident here and stays in host RAM. Decode is then pinned to a **single CPU core** (measured 0.91 of 4 cores busy with GPUs at 0%), which is the real ceiling: 48.5/160 GB VRAM is in use while 30.9 GB sits in RSS. Needs cards ≥27 GB to be worth revisiting. Re-tested at UD-Q4_K_XL (103.7 GB) to rule out the quant: decode was **unchanged at 12.6 tok/s**, confirming the ceiling is CPU, not quantization — on gfx906 the higher quant rides free. Quality at Q4_K_XL was *better* than the 27B on Finnish (correct terminology throughout vs four terminology errors and a case error) and equal on strict-JSON extraction, and it was more token-efficient (5 of 8 eval prompts completed in budget vs the 27B's 2 of 8). But **neither model solves hard reasoning through this stack**: on one bridge-crossing problem the 27B burned 6,000 tokens / 6.4 min and Flash-Next 10,000 tokens / 17.1 min, both still mid-deliberation, and Flash-Next's decode degraded 12.6 -> 9.7 tok/s as context grew (QSA attention cost). Both emit raw chain-of-thought into `content` with no `<think>` delimiters, which looks like a template/integration gap rather than a reasoning limit — worth retrying under vLLM/SGLang before concluding anything about the models. Verdict: not retained; the 27B gives comparable quality at 1.6x the speed on 2 GPUs instead of 10. |
| Muse-Glimmer-30B (meta-models) | Ran on GPUs 4+7, since displaced | Needs llama.cpp **b10369+** (`muse_glimmer` landed in PR #26841); the older b9222 pin could not load it. kquant-dynamic is 19.65 GB so TS=2 is required, not preferred. Output needs `reasoning_strength: low` — at the template default the model self-talks and that text leaks into `content`. `--mmproj` and the DFlash drafter are deliberately not wired in (upstream #26873, #26894). |

## Single-GPU picks (≤16 GB)

For lightweight / multi-replica setups. Q3_K_M is the practical ceiling on a Radeon VII for the 30B class — anything heavier triggers the VRAM-fit tax.

| Model | Quant | Approx VRAM | Notes |
|---|---|---|---|
| Gemma-4-26B-A4B-IT | QAT UD-Q4_K_XL | ~14.2 GB | Best general-purpose pick on 16 GB; QAT Q4 = near-bf16 quality. Tight on a single card — run with KV-q4 + short context (`-fa on --cache-type-k q4_0 --cache-type-v q4_0`). For replica×N throughput or more KV headroom, drop to non-QAT UD-Q3_K_XL (~12.5 GB). |
| Gemma-4-E4B-IT | QAT UD-Q4_K_XL | ~4.2 GB | 8B multimodal; QAT Q4 = near-bf16 quality at half the VRAM of the old Q8_0 (~8.2 GB). |
| Granite-4.2-8B | Q4_K_M | ~5 GB | Strong instruction following, tool calling, RAG / structured-output workflows. Use as a fast utility model alongside a heavier reasoner. |

## Tensor-split picks (multi-GPU)

For models above the single-GPU ceiling. Layer-mode tensor split costs roughly 2-13% per extra GPU on the reference fleet's PCIe-gen1-x1 mining-rig topology (measured on the gfx906 fork 6h stress). On modern PCIe gen3/4/5 the penalty is smaller.

| Model | Quant | Min GPUs | Why tensor-split |
|---|---|---|---|
| Gemma-4-31B-IT | QAT UD-Q4_K_XL | 2 | 33B dense at near-bf16 QAT Q4 (~17.3 GB); higher prose quality than the 26B MoE. |
| EuroLLM-22B | Q5_K_M | 2 | 22B dense translator; doesn't fit comfortably at Q5 on one card. |
| Qwen3.6-27B | Q4_K_M | 2 (per pair, `gpus_per_backend: 2`) | Hybrid dense at single-stream tensor-parallel speed; 5-pair layout gives both per-request latency and aggregate throughput. |
| Laguna-XS-2.1 | Q4_K_M | 2 (per pair, `gpus_per_backend: 2`) | 20.3 GB will not fit a 16 GB card, so TS=2 is the floor rather than a tuning choice. Five pairs is the throughput layout on a 10-GPU node. |
| gpt-oss-120b | MXFP4_MOE | 5 (per group, `gpus_per_backend: 5`) | 117B / 5.1B-active MoE; the all-rounder pick on a 10-GPU node — see the validated row above for measured throughput. |

> Other 30-32B models (Qwen3-32B, DeepSeek-R1-Distill, Qwen2.5-Coder, etc.) load on this hardware but aren't currently part of the reference fleet — add a `models:` entry to a node's `viiwork.yaml` and run `scripts/bench-sustained.sh` to add measured numbers.

