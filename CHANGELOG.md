# Changelog

## v2.20.3

Dependency and engine pin update. No configuration or API change.

- Go modules and the nested browser-check module updated.
- llama.cpp source and macOS pin `b13793`; prebuilt CUDA and Vulkan server
  images use `b13741`, the newest release with both.
- colibri `v2.5.0` (its obsolete HIP compatibility patch removed) and Basalt
  `v0.12.0`.
- FreeToken, colibri and Basalt CUDA images use CUDA `13.4.3`; the fusion
  Python base is `3.12.16`.
- llama.cpp and SystemOne translate operator `--mmap` and `--no-mmap` to
  `--load-mode` when running a binary that only supports the new spelling.
- vLLM `v0.36.0`, FreeToken `0.2.5` and Strata `v0.2.44` were already current.

Unit and multi-node integration suites pass.

## v2.20.2

Code cleanup. No change in behaviour, configuration or the API, and nothing
to do on upgrade.

- **About 500 fewer lines of Go.** Repeated code in the request path, the
  hybrid and remote backends, the node's CLIs and the supervisor now lives in
  one place each.
- **Unused code removed**, including response signing in `meshauth`, which
  nothing has called since v1.
- **Checked like a feature release**: the unit and multi-node suites pass, and
  the hot-path benchmarks allocate the same per request and per token as
  v2.20.1.

## v2.20.1

A session keeps its backend on a host that runs several backends of one model.
No configuration change.

- **New sessions are spread by load.** A new session goes to the backend with
  the fewest sessions active in the last ten minutes. Before, two sessions
  could share a backend while another was idle.
- **The host remembers a session's backend.** When it is busy the request
  waits for it, for no longer than reading the prompt again would take and at
  most half of `routing.queue_timeout`, and a session that had to move goes
  back on its next turn. Before, it moved at once and read its whole
  conversation again.
- **Needs a session header**, `X-Session-Affinity` or `X-Session-Id`. A
  request without one is placed as before (docs/mesh.md).

Tried on one Radeon VII host with Qwen4 and coding agents, one run each: two
sessions on two backends reread about 55,000 prompt tokens per finished app,
three sessions on two backends about 62,000. v2.20.0 reread about 570,000 with
three sessions on three backends. The setups differ, so this is not an exact
gain. With more sessions than backends, a long conversation stays on the
backend it shares: one of the three sessions finished half as much as the
others.

## v2.20.0

Three new engines, every engine viiwork ships on its newest release, and the
Messages API working with stricter models. This is beta1 to beta3 as one
release: the sections below describe each part. New since beta3: Strata's disk
cache is off by default. A node's `viiwork.yaml` needs no edit. **A Strata
model does need one**: its JSON must name the new engine directory.

**New since v2.19.1**

- **Engine `remote`**: a model served by an OpenAI-compatible server that is
  not a node, such as a rented GPU or a hosted API, published and routed like
  any other model (docs/remote.md).
- **Engine `basalt`**: `basalt serve`, for NVIDIA Blackwell cards (RTX 50
  series) only.
- **Engine `colibri`**: `coli serve`, with experts spread over card, RAM and
  disk. It was the slowest engine in our trials.
- **The Messages API** (`/v1/messages`, for Claude Code) now sends
  conversations that strict chat templates accept, such as Mistral 5 Nano's.
- **Release notes** are the version's section of this changelog.

**Engines, and what each has done with a model**

| Engine | v2.19.1 | v2.20.0 | Tested |
|---|---|---|---|
| Strata, gfx906 | 0.2.29 | 0.2.44 | serving on Radeon VII, and 30 minutes under load |
| Strata, NVIDIA | 0.2.29 | 0.2.44 | upstream's image, on an RTX 4090 |
| Strata, NVIDIA with kv_share | 0.2.29 | 0.2.44 | serves Qwen3.8-Flash-Next on an RTX 5090; a saved session loaded into a fresh engine on an RTX 4090. **Sharing between two hosts is not tested** |
| llama.cpp | b12973 | b13709 | NVIDIA and gfx906 |
| vLLM | 0.32.0 | 0.36.0 | Granite 4.2 8B on two RTX 4090s, 10 minutes under load |
| Basalt | new | 0.11.0 | 0.10.0 on an RTX 5090. **0.11.0 is built only** |
| colibri | new | 2.4.0 | NVIDIA |
| FreeToken | 0.2.5 | 0.2.5 | unchanged |

**Upgrading a Strata host**

- `exe` and `lib_dirs` in the model's JSON name an engine directory:
  `0.1.94-linux-x86_64-cuda-cuda13` for upstream's image, and
  `0.1.96-linux-x86_64-cuda-cuda13` for the kv_share (kvx) image.
- An older JSON may name `/opt/strata/data/expert-profile.bin`. That file is
  now `/opt/strata/terminal/data/expert-profile.bin`, and a model that names
  the old path exits while loading.
- The engine version is part of a saved session's fingerprint. Move all hosts
  of a kv_share group together; the group starts with an empty cache.

**Strata's disk cache**

- **Strata's disk cache for conversations is off unless you ask for it.**
  Strata turns it on by itself, up to 32 GiB beside the model's pack, and every
  write is a whole conversation (4.2 GB at 237k tokens), which wears an
  ordinary SSD. A node now starts a backend whose JSON has none of the
  `--conversation-spill-*` flags with that cache off, through a copy of the
  JSON, and logs it. **To keep it, name it in the JSON's `args`**, for example
  `"--conversation-spill-dir", "/scratch/strata-spill"`. A JSON with any of the
  flags is used unchanged, as is one whose engine does not know them.
- **The disk cache is documented** (docs/models.md, "Keeping conversations on
  an SSD"). On a WD SN700, a 26k-token conversation that had left RAM usually
  came back in 1-2 s instead of 11 s, also after a restart with
  `--conversation-spill-persist`. For Strata it replaces `kv_share.local`.
- A disk cache smaller than the conversations held in RAM can rewrite them for
  as long as the engine is idle (upstream, open: Strata #11822). With
  `--conversation-spill-persist`, make it larger than the RAM cache.
- **Speed against 0.2.13** (Qwen3.8-Flash-Next, the same RTX 4090, two runs):
  0.2.13 kvx one request 132-156 tok/s and four at once 173-188 in total;
  0.2.44 upstream 142-163 and 190-211; 0.2.44 kvx (one run) 132-154 and
  194-219. The host was busy with builds, so read this as no slower.

**Tested on Radeon VII with the beta3 build, 2026-12-26**

- **30 minutes under load on one node**, Granite 4.2 8B on llama.cpp beside
  Qwen3.8-Flash-Next on Strata: 166 answers, all correct, and no backend
  restarted. 46 more requests were refused with a 429, as intended, because
  two clients shared a model with one slot.
- **The prompt-reading check left open in beta1 is closed.** Granite reads a
  12k prompt at 402 tok/s on b13709 against 397 on b12973, on the same card.
  Qwen4-35B-A3B reads 27k tokens at 942 tok/s, against 712 before.
- **Strata 0.2.44**, two cards per backend: Qwen4-35B-A3B generates 54-55
  tok/s and reads 27k tokens at 1,050 tok/s and 64k at 1,149.
  Qwen3.8-Flash-Next on five cards generates 31 tok/s and reads 27k at 633.
- **The disk cache default**, with this version's code: Qwen3.8-Flash-Next split
  over five cards started with the cache off, answered correctly and wrote no
  cache files.

**vLLM 0.36.0 on two RTX 4090s, 2026-12-26**

Granite 4.2 8B (bfloat16), one backend per card, 8 slots of 24,576, under a
node: 53 tok/s for one request, 208 for four at once, and a 20k prompt read at
6,363 tok/s. A tool call and a file edit were right. In 10 minutes with twelve
clients it answered 373 requests, 370 correctly; the other three ran to the
length limit. No request failed and no backend restarted.

**Known gaps**

- A kv_share group of two hosts has not been run on Strata 0.2.44.
- Basalt 0.11.0 has not served a model.

## v2.20.0-beta3

Every engine viiwork ships moves to its newest release. viiwork's own code,
API and configuration keys are unchanged since v2.20.0-beta2, so a node's
`viiwork.yaml` needs no edit. **A Strata model does need one**: its JSON must
name the new engine directory (below).

| Engine | Was | Now | Has it served a model? |
|---|---|---|---|
| Strata, NVIDIA | 0.2.36 | 0.2.44 | upstream's image, Muse Glimmer 1.5 on an RTX 4090 |
| Strata, gfx906 | 0.2.36 | 0.2.44 | 0.2.42 yes, on gb5; 0.2.44 is built only |
| Strata, NVIDIA with kv_share | 0.2.36 | 0.2.44 | no, built only |
| llama.cpp | b13537 | b13709 | yes, NVIDIA and gfx906 |
| vLLM | 0.35.0 | 0.36.0 | no, built only |
| Basalt | 0.10.0 | 0.11.0 | no, built only |
| FreeToken, colibri | 0.2.5, 2.4.0 | unchanged | already the newest releases |

**Upgrading a Strata host**

- `exe` and `lib_dirs` in the model's JSON name an engine directory:
  `0.1.94-linux-x86_64-cuda-cuda13` for upstream's image, and
  `0.1.96-linux-x86_64-cuda-cuda13` for the kv_share (kvx) image.
- The engine version is part of a saved session's fingerprint. Move all hosts
  of a kv_share group together; the group starts with an empty cache.

**Engines**

- **Strata v0.2.44** (464a7bde), one step past the v0.2.42 described below.
  0.2.43 added a Hy4.1-Flash GGUF engine and 0.2.44 made NemoChonk (Mistral 5
  Nano) faster; the main and q4_lite engines, which run Qwen3.8-Flash-Next and
  Qwen4-35B-A3B, are still upstream's 0.1.94 packages. The gfx906 patch and
  the kvx overlay applied unchanged (janit/Strata 34ebe308, tag
  `v0.2.44-kvx9`, tests 243 + 119 + 27).
  The kvx image is built with `BUILD_HY4=0`: 0.2.44's Hy4 engine does not
  compile for sm_86, 89 and 120 (ptxas, too much shared memory).
- **llama.cpp b13709** (was b13537), the newest build with `server-cuda` and
  `server-vulkan` images. No flag the engine passes was dropped, and the saved
  slot format is the same. New flags: `--kv-offload-dir`, `--prompt-hints`.
  llama.cpp now reads `/etc/llama/config.ini` instead of
  `/etc/llama.cpp/config.ini`. `--prompt-hints` is on by default.
- **vLLM v0.36.0** (was v0.35.0) and **Basalt v0.11.0** (was v0.10.0; Mistral 5
  Nano decodes about 40% faster on one card by upstream's numbers).

**Measured with these versions, 2026-12-26** (docs/models.md)

- **Muse Glimmer 1.5 30B on one RTX 4090**: Strata 0.2.44 is fastest for one
  user (173-184 tok/s of new code, 368 editing a file), llama.cpp b13709 reaches
  139-161 and 266, and serves four requests at once better (270 against 200
  tok/s in total). All solved 6 of 6 coding problems.
- **Mistral 5 Nano on five Radeon VIIs**: llama.cpp b13709 with the model's MTP
  helper gives 34 tok/s of new code and 46 editing a file. A 9k prompt reads at
  333 tok/s and a 60k one at 199 (5 minutes), but past 100k tokens reading
  falls to about 80 tok/s, so very long prompts are not practical on these
  cards.
- **chonk.cpp v2.4.2** (a llama.cpp fork that the `llamacpp` engine runs
  through `binary`; not an image of ours) serves Mistral 5 Nano on forge-white,
  one RTX 5090, 4 slots of 262,144. Average of two runs against v1.2.2: code
  126 tok/s (was 92), prose 104 (84), a 45k prompt at 3,990 tok/s (3,040), four
  requests at once 149 tok/s in total (95). A 200k-token needle was found. It
  crashed with Glimmer's dflash helper at `--spec-draft-n-max 8` and four
  requests at once; the default of 3 was stable.

**Known gaps**

- The prompt-reading speed of Qwen4 on gfx906 with llama.cpp b13709 is not
  measured.
- Basalt needs a Blackwell card (RTX 50 series).

**Strata v0.2.42, the step before**

- **Strata v0.2.42** (was v0.2.36; commit 64056e7d). The CUDA image is
  upstream's `0.2.42-cuda13` by digest, with engine and q4_lite packages
  0.1.94. New since 0.2.36: a faster Qwen4-35B-A3B engine with crash fixes,
  Muse-Glimmer 1.5 30B, DeepSeek-V4.1-Flash-1214 and more NemoChonk builds.
  - **kv-export moved with it**: the janit/Strata `kvx` overlay is at BASE
    v0.2.42 (bd0b901b, tag `v0.2.42-kvx8`). Upstream still has no session endpoints. Its `SAVE`
    and `RESTORE` now accept `--peer-device`; the overlay's `SAVEC`, `SAVEX`
    and `IMPORT` still refuse it. Overlay tests 243 + 119 + 27.
  - **A host's Strata JSON must name the new engine directory**,
    `0.1.94-linux-x86_64-cuda-cuda13`, in `exe` and `lib_dirs`. Upstream's
    image and the kvx image use the same name again (at 0.2.36 they were
    0.1.84 and 0.1.87).
  - The engine version is part of the session fingerprint, so a kv_share
    group must move all its hosts together, and starts with an empty cache.
  - **The gfx906 patch is smaller** (`docker/strata/gfx906-v0.2.42.patch`):
    upstream took over the deferred-GDN and hipBLASLt guards. The HIP aliases
    and the R9700 prefill exclusion remain, and one new guard in
    `dflash2.cpp` takes the HIP branch on gfx906 too.
  - **gfx906 tested on gb5, 2026-12-25** (off-mesh, five backends of two
    cards, Qwen4-35B-A3B Q4_K_S, production's own flags): against 0.2.32 the
    same day, one request reads a 16k prompt at 903 tok/s (was 705) and a 64k
    one at 1,039 (was 856); generation is about the same (57-59 tok/s, was
    58-68). Five 16k prompts at once took 40.5 and 33.9 s (was 41.5). A
    174k-token needle was found, no backend respawned. On one card a 19.6k
    session was saved, and imported after an engine restart: 3.9 s for the
    turn, 48.1 s cold. Import on a second host was not tested.
  - **gb5 serves it since 2026-12-26** (image tag `...-kvx8-layered`: this
    build's `/opt/strata` and `viiwork` over the 0.2.32 image, same ROCm).
  - **Images built on teddy, 2026-12-25**; the CUDA ones have not served a
    model yet and are not deployed: `strata-cuda:v0.2.42-kvx8` (kvx with the q4_lite shape,
    sm 86/89/120), `viiwork-strata-cuda:v2.20.0-beta3-kvx0.2.42` and
    `viiwork-strata:v2.20.0-beta3-strata0.2.42-kvx8` (gfx906, both shapes).

## v2.20.0-beta2

- **The Messages API translates into a conversation strict chat templates
  accept** (`internal/api/anthropic`). Claude Code failed on Mistral 5 Nano
  ("Server error", retrying) because its template allows one system message
  only, at the start, and wants the assistant next after tool results, while
  Claude Code sends system messages mid-conversation (its hook output and
  reminders) and returns tool results with text in one turn. Now a system
  message inside `messages` joins the turn beside it, text sent with tool
  results is added to the last result, and adjacent user messages merge. A
  tool result with an image beside it keeps its user message. Qwen's
  templates accepted both shapes, so nothing changes for them but the
  layout. Verified by rendering recorded Claude Code requests through
  Nano's unmodified template (docs/api-integration.md).
- **`release-sign.sh` rebuilds the public tree.** It now leaves out the
  private-only sources that `publish.sh` excludes, from one shared list
  (`scripts/private-sources.txt`), so its rebuild matches CI's archives
  again. v2.20.0-beta1 was signed this way.

## v2.20.0-beta1

Two new engines, Basalt and colibri, and the engine pins moved
(`docker/pins.env`). A beta: the gfx906 prefill check below is still open.

- **New engine `basalt`** (`internal/engine/basalt`): `basalt serve` from
  [Basalt](https://github.com/jesdga95/basalt) v0.10.0 (a4cfc94f), NVIDIA
  Blackwell only. `path` is a `.basalt` pack; `basalt:` sets `binary`,
  `kv` (default int8) and `gpu_mode` (peer, split or pool, passed only for
  two or more cards). Readiness comes from `/health`'s `loaded` (the
  endpoint answers 200 while loading) and slots from `/metrics`. The default
  startup timeout is 30 minutes. `make docker-basalt` builds
  `viiwork-basalt` with the Qwen4 and Mistral 5 shapes; no published image.
  On one RTX 5090 (docs/models.md): Qwen4-35B-A3B NVFP4 decodes at 440-1,015
  tok/s and prefills at 32-36k tok/s, and finished 65 fu-todo apps against
  Strata's 19. Mistral 5 Nano and Qwen3.8-Flash-Next packs also run.
- **New engine `remote`** (`internal/engine/remote`, docs/remote.md): a
  model served by an OpenAI-compatible server that is not a node, such as a
  rented GPU behind TLS or a hosted API. The backend is the node's own
  binary run as `viiwork remote-backend`, a forwarding proxy with no
  weights: `path` is the upstream's base URL, `remote:` names the
  upstream's model, the variable holding its key and the first-byte
  timeout. It holds `parallel` slots and refuses 429 when they are full,
  and forwards no client or mesh header. The model is published, routable
  and aliasable like any other.
- **Release notes are the tag's `CHANGELOG.md` section**
  (`scripts/release-notes.sh`), with an "Unsigned until" line that
  `release-sign.sh` removes once the release is signed.
- **New engine `colibri`** (`internal/engine/colibri`): `coli serve` from
  [colibri](https://github.com/JustVugg/colibri) v2.4.0 (3f367b9b), experts
  tiered over card, RAM and disk, on CUDA, gfx906 (HIP, with
  `docker/colibri/hip-v2.4.0.patch`) or the CPU. `path` is a directory
  written by `coli import`; `colibri:` sets `binary` and `vram`. It serves
  one prompt at a time, so keep `parallel: 1`. `make docker-colibri` and
  `make docker-colibri-cuda`; no published image. Slower than every
  incumbent on an RTX 5090 and a 4070 Super, and its tool calls were
  unreliable on the 5090.

- **Strata v0.2.36** (was v0.2.29, commit 498e8344; v0.2.32 on
  2026-12-16, then moved again on 2026-12-21). The CUDA image is
  upstream's `0.2.36-cuda13` by digest. Its main engine package is
  0.1.84, published with v0.2.34; 0.2.35 and 0.2.36 changed only
  NemoChonk's engine (0.2.36 adds a native NemoChonk-Nano-95B-A7B, that
  is Mistral 5 Nano, `strata-nemochonk` 0.1.88). The q4_lite package is
  0.1.84 and still pinned. kv-export moved with it: the janit/Strata
  `kvx` overlay is at BASE v0.2.36 (47abf244, tag `v0.2.36-kvx7`). It
  applied cleanly. Tests 243 + 119 + 27. Upstream still has no session
  endpoints. A kvx image builds the engine from the tree, which says
  0.1.87, so its engine and q4_lite directories are
  `0.1.87-linux-x86_64-cuda-cuda13`, not upstream's 0.1.84. A host's
  Strata JSON `exe` and `lib_dirs` must name the directory of the image
  it runs. Until 0.2.29 the two were the same.
- **Images built on teddy, 2026-12-21, not deployed:**
  - `strata-cuda:v0.2.36-kvx7` (kvx with the q4_lite shape, sm 86/89/120);
  - `viiwork-strata-cuda:v2.20.0-beta1-kvx0.2.36` (viiwork layered on it);
  - `viiwork-strata:v2.20.0-beta1-strata0.2.36-kvx7` (gfx906, both
    geometries compiled).

  None has served a model yet.
- **The gfx906 patch is re-cut for 0.2.36** (`docker/strata/gfx906-v0.2.36.patch`).
  It is the 0.2.32 patch with its `gemm.cu` hunks moved past a new
  RTX 30 block. The 0.2.32 notes below still say what it carries.
- **The 0.2.32 re-cut**, for the record. Upstream now excludes gfx906
  from most of the CUDA-only guards 0.2.29 needed patched. What is left:
  - the HIP aliases;
  - the deferred-GDN guards;
  - 0.2.32's R9700 (gfx1201) prefill GEMM, left out of a gfx906 build;
  - `bf16_out`'s hipBLASLt call, now under the guard of its definition.
- **Served on gb5 (Radeon VII / MI60, gfx906) off the mesh on v0.2.32, 2026-12-16.**
  ISTA-DASLab's new K-quant Qwen4-35B-A3B builds (revision fb2076cf),
  prepared as upstream's setup does: the trunk view, the pack, MTP from
  the in-file blk.40, and the Q8_0 PLE table. They run on
  `build-906-q4/strata`. Every needle was found:
  - **GSQ-RCO-Q3_K_XXS, one Radeon VII, 64k context:** prefill 200-360
    tok/s, decode 70-110 tok/s, needle at 55k tokens.
  - **GSQ-RCO-Q3_K_XXS, two Radeon VIIs, 262k context:** prefill 480-890
    tok/s, decode 56-64 tok/s, needle at 174k tokens.
  - **GSQ-RCO-Q4_K_S, two Radeon VIIs, 262k context:** within 3% of
    Q3_K_XXS on prefill and the same on decode. Upstream measures its
    quality as much better (KL 0.021 against 0.086). 2-4 GB of VRAM free
    per card.
  - **GSQ-RCO-Q4_K_S, one MI60 (32 GB), 262k context:** all experts
    resident, prefill 160-290 tok/s, decode 80-90 tok/s.
  - **kv-export on one Radeon VII:** a 19,796-token session was saved
    (388 MB, 1.9 s). After a container restart it was imported (0.74 s),
    and the same turn took 4.3 s instead of 64 s, with 19,601 of 19,605
    tokens cached and an identical answer.
  - **Published Q3_K_XXS file:** its sha256 (34b840dd) is not the one
    0.2.32's setup pins (the makers' pre-release upload, as the release
    notes say). Q4_K_S matches its pin.
- **llama.cpp b13537** (was b12973; b13327 on 2026-12-16). It is the
  newest build with both server-cuda and server-vulkan images and a
  GitHub release, so the images and a Mac's download are the same build
  again. b13559 was the newest release on 2026-12-21, but it had no
  images. Between b13327 and b13537:
  - no flag the llamacpp or systemone engines pass was removed;
  - `/v1/systemone` gained request keys and lost none;
  - the slot save file (`LLAMA_STATE_SEQ_VERSION` 4, the SCKP checkpoint
    and SDFT draft appendix) is unchanged, so kv_share replicas carry
    across.

  `GGML_TYPE_COUNT` has been 144 since b13327. That is only because
  of `GGML_TYPE_PTQ1_0` = 143, a weights-only type. The state parser's
  bound stays 63, since every cache type is below 44. The comment now
  says so.
- **Open check: gfx906 prefill.** The figures below are from b13327.
  b13537 has not been built or measured on gfx906, so the prefill drop
  should be re-measured before gb1 moves. b13327 against b12973 on the
  same card:
  - **granite-4.2-8b, one card:** decode +5%, 12k prefill -18% (467 against
    571 tok/s, steady over two runs);
  - **Qwen3.8-27B, two cards:** decode +6%, 18k prefill -7%.
  Both builds fall back from flash attention over K/V rows on gfx906.
- **vLLM v0.35.0** (was v0.32.0; still the newest release on
  2026-12-21). The image builds (Python 3.14, CUDA
  13.2), and every flag the engine passes and the
  `vllm:num_requests_running` metric are still there. Not served: no node
  runs vLLM under this pin yet.
- FreeToken stays 0.2.5, still the newest release.

## v2.19.1

- **FreeToken 0.2.5** (was 0.2.3) in `docker/Dockerfile.freetoken`, and in
  `docker/compose.freetoken.yaml`, whose example still pinned 0.2.1. 0.2.5
  compiles its JIT kernels with NVRTC into `~/.cache/freetoken/jit`, which
  the compose file's `~/.cache/freetoken` volume already keeps, and its
  kernel-cache wheel (`0.2.5+cu130`, matched by the build) now holds only
  the ggml kernels of GGUF models. The image stays on a devel CUDA base:
  those kernels without the wheel, and FlashInfer, still call nvcc. 0.2.4
  and 0.2.5 add Qwen4-35B-A3B (HF, NVFP4 and GGUF, MTP and DFlash 2
  drafts) and `--tp-size` across one host's GPUs. The image builds and
  `ft --version` reports 0.2.5; no mesh node runs FreeToken, so it has not
  served under this release.

## v2.19.0

- **A hybrid gate can choose among labels** (`choices:`, `docs/hybrid.md`).
  A systemone step with `choices` in place of `criteria` asks the decision
  model one `choice` question, and templates read
  `.Steps.<gate>.choice`, `probabilities` and `confidence`. routing-coder
  can grade a task easy, medium or hard in one call of about a second
  instead of asking "hard?" and then "easy?". Replayed over 76 Claude Code
  openings, the choice sent read-only research subagents to easy, build
  and pull-request steps to hard, and a bare "hello" to medium, which the
  two yes/no gates had called easy. The routing line logs a choice as
  `gate=hard(0.62)`.

## v2.18.3

- **A hybrid gate can grade the message that opened the conversation**
  (`input: '{{ .First }}'`, `docs/hybrid.md`). A step's `input` is a template
  rendered in place of the last user message, and `.First` is the
  conversation's first user message. Without it, a re-grade after a pin
  expired or the backend restarted judged whatever came last, which in a
  coding agent's session is usually a tool's result, and moved a session to
  the easy tier. routing-coder grades both gates this way.

## v2.18.2

- **A hybrid gate can cap its input** (`max_input_chars`, `docs/hybrid.md`).
  A longer input keeps its first quarter and last three quarters of the cap,
  with a marker naming how much was left out, so a decision model with a
  fixed batch still sees the ask at either end of a long pasted turn. Clef's
  4096-token batch refused a turn of 8,804 tokens, and the gate's error path
  sent it to medium ungraded; routing-coder now caps both gates at 10,000
  characters (Go source fits to about 13,000; dense data runs about one
  character a token and can still overflow).
- **A gate that was asked and failed is logged as `<gate>=error`**, not as
  "no gate asked".
- **The gfx906 Strata image builds on 0.2.29.** Its patch adds
  `STRATA_HIP_GFX906` to six CUDA-only guards of 0.2.29's grouped-batch path
  (`session.cpp`, `verify.cpp`), whose kernels the HIP build does not compile,
  so the engine failed to link.

## v2.18.1

- **Strata 0.2.29** (`STRATA_VERSION`, commit `3f72fa2`): Qwen's updated MTP
  draft layer for Qwen4-35B-A3B (about 7-10% faster decode, answers
  unchanged), opt-in DFlash2 drafting on NVIDIA, the q4_lite engine at
  0.1.77, and the fix for answers left inside the thinking after a code
  fence. The CUDA image sits on upstream's `0.2.29-cuda13` by digest again.
- **The gfx906 Strata image carries kv-export.** `docker/Dockerfile.strata`
  applies the kv_share overlay's patch (janit/Strata, branch `kvx`, pinned by
  commit and sha256 as `STRATA_KVX_COMMIT` / `STRATA_KVX_PATCH_SHA256`) to
  both engines it builds, so a gfx906 backend can save and import sessions.
  The CUDA kvx image for kv_share groups is the overlay's own build,
  `v0.2.29-kvx5`. Two more HIP aliases for gfx906 (`cudaMemset2DAsync`,
  `cudaDevAttrIntegrated`).
- **Hybrid passthrough waits for a busy model, and fails loudly when one is gone** (`docs/hybrid.md`). `wait:` keeps asking a full model, and `on_busy:` names the later passthrough step that takes that one turn once the wait runs out (the sticky pin stays). `availability.fail_after` refuses with a 500 (`model_unavailable`, naming the step and model) once a model a step calls has had no host serving it that long, an alias judged by its own target, instead of falling back unnoticed. Every routing decision is one line in the node's log.
- **Automatic `--threads` counts physical cores, not hardware threads** (llamacpp and systemone engines). llama.cpp's CPU work is bound by memory bandwidth, so a second thread per core adds nothing, and its threads synchronise on every op, so one thread delayed by other work stalls them all. On grizzly (64-core EPYC 7742, GLM-5.3-Flash with experts in host RAM) the old default of `--threads 128` gave 0.9–2.6 tok/s decode; 48 threads gave 12–13 tok/s. New `hostinfo.PhysicalCPUs` counts the distinct cores among the CPUs the process may use, from sysfs; where it can't (e.g. macOS) the old CPU count is kept. An explicit `llamacpp.threads` or `-t`/`--threads` in args still wins.

## v2.18.0

- **A hybrid can be a router** (`docs/hybrid.md`, "Routing: passthrough
  steps"). A `passthrough: true` step ends the run by forwarding the
  client's whole request (history, system prompt, tools, `stream`, every
  parameter, the session key) to its model with only the name changed, and
  relays the reply as that model wrote it, so its `model` field names the
  model that answered. Fallback is the alias table's: point the step at an
  alias with fallbacks, which moves only when no member serves the target.
  `strip_words` removes routing keywords from the user's messages before the
  forward, so the model never sees them.
- **Sticky conversations** (`sticky:` in a rules file). A conversation keeps
  the passthrough step its first turn took, so the routed model's host reuses
  its KV cache: a pinned turn skips the program (no gate's latency) and goes
  straight there. Its key is the client's `X-Session-Affinity` or
  `X-Session-Id`, else a hash of its system prompt and first user message,
  which a client's title or summary request does not share; the key goes on
  as `X-Session-Affinity`, so the mesh keeps the conversation on one host
  too. `unless` re-routes, `ttl` (1h) forgets an idle one, and the table
  holds 4096 conversations in the backend's memory.
- **Rules templates gain functions**: `contains`, `hasPrefix`, `hasSuffix`,
  `lower`, `trim`, `firstWord`, `lastWord` (a keyword typed at either end of
  a message, which a request quoting that message mid-text does not have)
  and `has` (whether a step produced a result).
- **Hybrid fixes.** `.Input` reads the text parts of an array-of-parts user
  message, which it used to read as empty. A `stream: true` run that fails
  before its first chunk answers with a real status (a 429/503 the node
  retries) instead of an SSE error event on a 200.
- **llama.cpp: the generated `--tensor-split` steps aside** when the operator
  set one in `args` or asked for `--fit`: a build's `--fit` refuses to adjust
  parameters the user has already fixed, and an operator's split is theirs.

## v2.17.0

- **Hybrid models: a rule program over the fleet** (v2.17, `docs/hybrid.md`).
  A hybrid is a fake model in the spirit of an alias being a fake model that
  is a link: one name clients call like any other model — `/v1/models`,
  `viiwork top`, autodiscovery, aliases, the mesh — backed by a group of real
  endpoints and a rule program written in the configuration. New engine
  **`hybrid`**: the backend is a small Go process with no weights — the
  node's own binary, as `viiwork hybrid-backend` — that runs an ordered rule
  program over other models on the mesh and answers as one model. New engine
  block-free; `models[].path` is the rules file, not weights (the `strata`
  precedent), validated when the node loads and again when a backend starts,
  so bad rules refuse the model up front. No GPUs, no VRAM: the backend runs
  on the CPU, and `parallel` is the number of concurrent judgements. The
  engine has no block of its own.
  - **The first use case** is the scope-drift judgement: gate with a decision
    model (~0.2 s), judge with a chat model only when the gate's probability
    earns it, and answer from the gate alone when the judge is down.
  - **The rules file** (`docs/hybrid.md`): ordered steps, each a call step
    (`model:` a mesh model, chat or decision) or an answer step (`answer:` a
    terminal template); `when` renders a Go template over `.Steps` and
    `.Input` to a boolean and skips a step when false; per-step timeouts with
    `on_timeout`/`on_error` jumps to a later step; `systemone: true` asks a
    decision model a typed question (`POST /v1/systemone`, result `{p,
    verdict}`), otherwise the step is a chat completion; `json_output` parses
    a chat reply into the step result; the program must have at least one
    terminal path, and a step may not name the hybrid itself (the loop guard
    refuses it at load and at run).
  - **The backend** binds 127.0.0.1 only, on the node-assigned loopback port,
    and answers only to its own model's name; a request that finds no free
    slot is refused with 429 (the node treats it like any backend's refusal);
    `stream: true` passes the generating leg's SSE through and closes with
    the answer step's text. A hybrid is a normal text model: published,
    routable, aliasable, peer-forwarded like any other.
  - The node publishes its own API URL to the engine environment as
    `VIIWORK_SELF_API` once it has listened, and the engine refuses to launch
    a hybrid backend without it — a backend that cannot reach the node would
    fail at its first request, and the startup timeout is where an operator
    would find out.

## v2.16.0

- **Decision models: `POST /v1/systemone`** (v2.16, `docs/systemone.md`).
  A decision model answers typed questions about a JSON state with one JSON
  document — llama.cpp's decision endpoint — and refuses text generation
  outright. New engine **`systemone`**: it drives `llama-server` like
  `llamacpp` (slots, pinning, probes), launches with `--slots` and the
  decision prompt cache off, calls a backend ready only when the loaded
  checkpoint reports `decisions` in its `output_modalities`, and gates the
  binary at **llama.cpp b12973** per model at staging.
  - **A modality, not a dialect.** The model publishes `modality:
    "decision"` from launch (new engine capability `ModalityReporter`, so
    the router knows while backends still load — a question during a cold
    start queues, it is not refused), is kept out of `/v1/models`,
    `/api.json` and `/v1/model/info`, and gets a "decision only" badge on
    `/mesh` and no chat link. Chat naming it is 400 `model_modality`
    pointing at `/v1/systemone`; a question naming a text model is 400 the
    other way. `meshapi` gains `ModalityDecision` and the path constant;
    no wire field changes.
  - **Verbatim forwarding, shared dispatch.** The request travels the mesh
    exactly as it arrived — there is no OpenAI translation to make — and
    runs on the chat path's machinery: strict forward admission, origin
    queue, refusal marks, counters, `?task=` tags, and prompt history
    showing the state as the prompt and the answer document as the output.
  - **Aliases may target decision models** (`ResolveDecision`); their
    fallbacks must be decision-listed, so a question never falls back to a
    text model. A decision request is offered only hosts that *say*
    decision — absent is not evidence, as with the image answer — and a
    full decision host is waited for, never traded for a text host of the
    same name.

## v2.15.1

- **kv_share runs on Qwen4-35B-A3B.** The kv_share fork moves to Strata
  v0.2.28 (`v0.2.28-kvx4` on janit/Strata, branch `kvx`) and builds the
  Qwen4 shape engine from the patched tree (`build.sh v0.2.28 --shape
  q4_lite`): upstream ships that engine only as the signed `strata-q4-lite`
  package, which has no session endpoints, so a Qwen4 host on it shares
  nothing. A kv_share host's Qwen4 JSON names the image's own engine,
  `…/shapes/q4_lite/engine/0.1.75.0-linux-x86_64-cuda-cuda13`, and the engine
  version is in Strata's fingerprint: move a group's hosts together, and start
  a group that leaves the feed's engine empty. The fork's build also puts
  install-RPATH flags on v0.2.28's cmake lines, whose binaries otherwise carry
  the build machine's CUDA directory and fail packaging.
- Measured on the two RTX 5090 hosts (group `qwen4-5090`, 1 GbE): a
  45,000-token session's replica is 640 MB, the spill host served the next
  turn with 44,996 of 45,036 prompt tokens from the imported copy, and its
  published import cost is 40 ms per 1000 tokens. No viiwork code changed:
  the node's kv_share is the one v2.11 shipped.

## v2.15.0

- **Claude Code works against the fleet: a node serves Anthropic's Messages
  API on `/v1/messages`.** Point `ANTHROPIC_BASE_URL` (or qlaude) at any node
  and name any model or alias the mesh serves. It is the second client API
  dialect (contract C8), `internal/api/anthropic`: the node the client
  reached translates the request into a chat completion and the reply back,
  so routing, aliases, `?host=`/`?prefer=`, sessions, the queue and
  forwarding are unchanged, members receive OpenAI, and a node of any
  earlier version executes a forwarded request as before. Only the entry
  node needs v2.15.0. Streaming gives Anthropic's events, tools and
  `tool_choice` map to OpenAI functions, `thinking` turns reasoning on and
  returns it as thinking blocks, usage reports cache reads as
  `cache_read_input_tokens`, errors have Anthropic's shape, and a stream cut
  short ends with an `error` event. Server tools, `cache_control` and
  returned thinking blocks are dropped; `/v1/messages/count_tokens` is not
  served. Tested with Claude Code 2.1.337 through qlaude (self-test and an
  edit-and-run task) on Qwen4-35B-A3B. `docs/api-integration.md`.
- **`internal/api`:** `ResponseTranslator`, which nothing called, is replaced
  by `ResponseWrapper`, a writer the handler puts in front of the client
  before anything is written. The OpenAI dialect does not implement it, and
  the request-path benchmarks are unchanged.

## v2.14.1

- **The Strata pin is v0.2.28** (was v0.2.23; `STRATA_COMMIT` `e654c31`).
  Nodes on the kv_share fork are not affected.
  - **Qwen4-35B-A3B comes from the release.** Strata carries it since 0.2.26
    as a separate engine compiled for the model's shape (`q4_lite`), so the
    Niko1221/Strata#7774 tree of v2.14.0, `/opt/strata-qwen4`, and its pins
    (`STRATA_QWEN4_REPO`, `STRATA_QWEN4_COMMIT`) are gone. **A Qwen4 model's
    JSON and `strata.dir` must move:** on gfx906 the `"exe"` is
    `/opt/strata/build-906-q4/strata` (the image builds the release checkout
    a second time with `-DSTRATA_GEOMETRY=q4_lite`); on CUDA it is the
    signed `strata-q4-lite` 0.1.74 package,
    `/opt/strata/components/shapes/q4_lite/engine/0.1.74-linux-x86_64-cuda-cuda13/strata`,
    with that directory in `"lib_dirs"`. Both use `strata.dir:
    /opt/strata/terminal`, the release's server. A model copy prepared with
    the PR's tools loads unchanged.
  - **CUDA:** upstream had published no `0.2.28-cuda13` image, so
    `STRATA_CUDA_IMAGE` is the local `strata-cuda-base:0.2.28` that
    `scripts/build-strata-cuda-base.sh` makes. The Qwen engine is 0.1.73:
    **a model on this image changes its JSON's `exe` and `lib_dirs` from
    `…/engine/0.1.69-linux-x86_64-cuda-cuda13` to
    `…/engine/0.1.73-linux-x86_64-cuda-cuda13`**. The script now puts the
    feed's shape engines (hy4, inkling2, ling32, q4_lite) in the image as
    upstream's own image has them, checks the q4_lite package against
    `STRATA_CUDA_Q4_LITE_SHA256` beside `STRATA_CUDA_ENGINE_SHA256`, and asks
    the feed for `cuda13` alone: listing every flavor stopped it, since
    0.2.28's feed has no `rocm-igpu` package.
  - **gfx906:** the patch, `docker/strata/gfx906-v0.2.28.patch`, adds
    `cudaErrorInvalidValue` (for `gdn_chunk.cu`) to the three aliases it
    carried, and includes the runtime in `kernels/kv_fp8.hpp`, whose
    `__forceinline__` clang HIP does not define first as nvcc does; without
    them neither engine compiles.
  - **Served** on 2026-12-05: Qwen4-35B-A3B on two RTX 5090 (four slots of
    262,144 each; four requests decode 356 tok/s together, twice the PR
    build; a 169,782-token needle read at 9,000 tok/s) and on three pairs of
    Radeon VIIs (one slot each, 46–56 tok/s). Several Strata backends on one
    host need `--mmap-experts` (see docs/models.md); gfx906 backends need one
    slot each, since the multi-slot path faulted a card.

## v2.14.0

- **Qwen4-35B-A3B** runs on two engines, at 262,144 tokens per slot and more.
  Benchmarks, configs and the Strata preparation steps are in
  [docs/models.md](docs/models.md#qwen4-35b-a3b); thinking levels in
  [docs/thinking-models.md](docs/thinking-models.md#qwen4-35b-a3b). FreeToken
  has no release that loads it, and the pinned vLLM image does not either.
  - **llama.cpp:** the pin is **b12973** (was b12359, v1.0.0), the first build
    whose `qwen4exp` reads Qwen4's shape (it needs b12969). Upstream publishes
    CUDA and Vulkan images for it, so `LLAMA_CPP_IMAGE_BUILD` is the pin itself
    (was b12375), and a Mac fetches the same build (`LLAMA_CPP_MACOS_SHA256`
    changes with it). No `llama-server` flag was removed between the two builds;
    the slot save file stays at version 4 and `GGML_TYPE_COUNT` at 44, so the
    kv_share parser reads both (a replica has not been carried between them).
  - **Strata:** no release loads it; Niko1221/Strata#7774 does. Both Strata
    images build that PR, pinned by commit (`STRATA_QWEN4_REPO`,
    `STRATA_QWEN4_COMMIT` in `docker/pins.env`; bd90b8c on
    saatvik-viniak/Strata), into **`/opt/strata-qwen4`**, beside the release in
    `/opt/strata`, with its own server: the release's server refuses Qwen4's
    tokenizer. The engine is compiled for that model's shape alone
    (`-DSTRATA_GEOMETRY=q4_lite`). On gfx906 the v0.2.23 patch applies to the PR
    unchanged; the CUDA image compiles it for sm_86, 89 and 120 in a CUDA 13
    stage and loads the release engine's CUDA libraries (`lib_dirs`). A Qwen4
    model names `/opt/strata-qwen4/build-906/strata` (gfx906) or
    `/opt/strata-qwen4/build/strata` (CUDA) as its JSON's `exe` and
    `strata.dir: /opt/strata-qwen4/terminal`; every other model is unchanged.
    The two pins and the tree go once a Strata release carries the model.
    Both images served it under a node: the CUDA one on an RTX 5090 (four
    262k slots, healthy in 45 s), the gfx906 one on two Radeon VIIs.
  - **Measured** (one slot unless noted, every needle up to 255,903 tokens
    found): on one RTX 5090, llama.cpp decodes 192 tok/s and reads 7,758 tok/s
    at 255k, Strata 246 and 7,217, and Strata holds four 262k slots in 31 GB;
    on two RTX 4090, llama.cpp 130 and 6,753, or four slots at q8_0 KV; on two
    Radeon VIIs, llama.cpp 33 and 535 (at 213k), Strata 47 and 513.
- **The gfx906 llama.cpp image (`viiwork`, `docker/Dockerfile.rocm`) moves to
  ROCm 7.14**, from AMD's ROCm 6.2.4: llama.cpp refuses ROCm older than 6.3
  since b12414 (#31617), and AMD's own images stopped carrying gfx906 after
  6.2.4. The base is the community `mixa3607/rocm-gfx906:7.14-complete` that
  `viiwork-strata` already sits on, by digest. Its pin is renamed
  **`GFX906_ROCM_BASE`** (was `STRATA_ROCM_BASE`), and so is the build
  argument of `docker/Dockerfile.strata`: a build that passes
  `--build-arg STRATA_ROCM_BASE=…` must rename it. On Radeon VIIs, b12973 on
  this base answered correctly with Qwen4-35B-A3B, Qwen3.8-27B Q6_K (20 tok/s
  decode on two cards; the table in docs/models.md has about 15 for an older
  build) and granite-4.2-8b (58 tok/s on one), tool calls included.
  Upstream also dropped the FP8 version guard the Dockerfile's `sed` edits,
  so that line now changes nothing; it is kept for an older pin.

## v2.13.2

- **The Strata pin is v0.2.23** (was v0.2.18; `STRATA_COMMIT` `4560d03`).
  Nodes on the kv_share fork are not affected.
  - **CUDA:** `STRATA_CUDA_IMAGE` is upstream's
    `ghcr.io/niko1221/strata:0.2.23-cuda13`, by digest. Its Qwen engine is
    0.1.69: **a model on this image changes its JSON's `exe` and `lib_dirs`
    from `…/engine/0.1.64-linux-x86_64-cuda-cuda13` to
    `…/engine/0.1.69-linux-x86_64-cuda-cuda13`**. The image's
    `/opt/strata/terminal/COMMIT` (`199989c`) is a build upstream has not
    published; its server differs from the tag in one line (the tag also sizes
    a custom model file, `custom_models.own_path_inputs`), which a viiwork
    model never uses.
  - **gfx906 needs a patch again**: `docker/strata/gfx906-v0.2.23.patch` adds
    three HIP aliases (`cudaDeviceGetP2PAttribute`,
    `cudaDevP2PAttrNativeAtomicSupported`, `cudaDeviceGetPCIBusId`) that the
    new `peer_experts.cpp` calls, and the build passes
    `-DSTRATA_BUILD_INKLING=OFF`: the Inkling-2-Mini engine (0.2.19+) is on by
    default and enables CUDA in a gfx906 build, so configure stopped at
    "Failed to find nvcc" (upstream's own `docs/AMD_HIP.md` command fails the
    same way). Only `strata` is built. Paths are unchanged from v0.2.18.
  - **Upstream changes an operator will notice** (0.2.19-0.2.23): a request
    with no sampling on an `--mtp` model uses the model card's sampling again
    (0.2.22, #7070; since 0.2.20 it ran greedy); one accuracy fix in Qwen's
    prompt reading that can change answers after a few tokens (0.2.21, #6776);
    long-prompt NaN fixes at 24k-45k tokens (0.2.20, #6431). Inkling-2-Mini and
    Hy4-Flash are engines viiwork has not run.
  - **Served on gfx906 on 2026-11-29** (gb3, Qwen3.8-Flash-Next IQ3_XXS, one
    backend on five Radeon VIIs, 262,144 context, MTP; JSON unchanged from
    v0.2.18): needles at 43k, 161k and three at about 200k tokens all correct,
    prompts read at 866 to 988 tok/s (v0.2.18: 841 to 994), decode 40 to 44
    tok/s, no GPU reset. The CUDA image builds and starts; no card has served
    it, and the RTX 5090 nodes stay on the kv_share fork.

- **FreeToken 0.2.3** (was 0.2.1) in `docker/Dockerfile.freetoken`; its
  kernel-cache wheel `0.2.3+cu130` matches. The image builds; no mesh node runs
  FreeToken, so it has not served under this release.
- **Go 1.27.4** (was 1.27.2) in `go.mod` and every Dockerfile, and
  `golang.org/x/term` v0.48.0 (`x/net` v0.63.0, `x/sync` v0.25.0, `x/sys`
  v0.50.0 indirect). `memberlist`, `mdns` and `yaml.v3` are current. llama.cpp
  (b12359) and vLLM (v0.32.0) stay: neither has a patch release on its line.
- **The kv_share fork moves to Strata v0.2.23** (`v0.2.23-kvx1` on
  janit/Strata): same session file format and endpoints; engine 0.1.70, so a
  fork node's JSON names `…/engine/0.1.70-linux-x86_64-cuda-cuda13`. Upstream
  now fingerprints the MTP drafter differently, so a replica does not cross
  between a 0.2.13 and a 0.2.23 engine: move a kv_share group's hosts together.

## v2.13.1

- **The Strata pin is v0.2.18** (was v0.2.15; `STRATA_COMMIT` `6e38f58`).
  Nodes that run their own Strata image (the kv_share fork) are not affected.
  **Upstream's server has no session endpoints, so kv_share does not run on
  either image**: a node in a kv_share group stays on the fork.
  - **CUDA:** upstream publishes a cuda13 image for 0.2.18, so
    `STRATA_CUDA_IMAGE` is `ghcr.io/niko1221/strata:0.2.18-cuda13` again, by
    digest, and `make docker-strata-cuda-base` is no longer a step. The
    engine is 0.1.64: **a model on this image changes its JSON's `exe` and
    `lib_dirs` from `…/engine/0.1.60-linux-x86_64-cuda-cuda13` to
    `…/engine/0.1.64-linux-x86_64-cuda-cuda13`**; `strata.dir` and
    `strata.python` stay. `scripts/build-strata-cuda-base.sh` remains for a
    release with no image and follows upstream's new `tools/docker/` paths.
  - **gfx906:** upstream moved its tree at 0.2.16 (`engine/`, `terminal/`),
    so the server is now in `/opt/strata/terminal`: **a model on this image
    changes `strata.dir` and its JSON's `cwd` from `/opt/strata` to
    `/opt/strata/terminal`** (the expert profile moves to
    `/opt/strata/terminal/data/` too). The engine stays
    `/opt/strata/build-906/strata`. The patch is gone: upstream carries its
    two HIP aliases since 0.2.17.
  - **Upstream changes an operator will notice.** The route tail skip is off
    by default since 0.2.17 (`STRATA_ROUTE_TAIL_SKIP`; `=7` turns it back
    on): answers match a run without it, and decode is slower where it was on
    (NVIDIA; 47.0 against 50.8 tok/s on two A4000 in upstream's numbers).
    0.2.16 moved every engine to Strata's own kernels; upstream reports the
    same tokens as 0.2.15 on its test prompts. 0.2.18 adds the Hy4-Flash
    family as a separate engine (`components/shapes/hy4` in the CUDA image),
    which viiwork has not run.
  - **Served on CUDA, not yet on gfx906.** The CUDA image served
    Qwen3.8-Flash-Next (IQ3_XXS, four slots of 262,144, MTP, vision) on an
    RTX 5090 on 2026-11-22: loaded in 50 to 80 s, chat, an image, and a
    needle in a 43k-token prompt correct, the prompt read at about 3,860
    tok/s. The gfx906 image builds and starts its engine (`qwen4exp`) and
    server; no card has served it. With the old gfx906 `dir` the backend
    fails at once: `No module named 'serve'`.
  - **Parallel slots run without MTP drafts** on upstream's default ("Drafting:
    none in parallel slots"; a single request still drafts). Leave it: on the
    RTX 5090, four and eight requests at once ran 204 to 242 tok/s in all
    without the drafts and 161 to 219 with `--batch-mtp`, at 53 to 70 tok/s
    each either way. Against the fork on the same card (2026-10-23), needles
    at 117k, 148k and 200k tokens read at 3,728 / 3,628 / 3,561 tok/s (was
    3,541 / 3,466 / 3,457) and decoded at 200 to 208 tok/s, and four at once
    ran 53 to 64 tok/s each (was 41 to 50).

## v2.13.0

- **Modality: voice and image models in the mesh.** A model on
  `/v1/capacity`, `/v1/status` and `/v1/fleet/capacity` (model and host) may
  carry `"modality": "voice"` or `"image"`, published by a member that serves
  something other than a text LLM (viiwork-voice, which joins as an ordinary
  `node`). Absent is text, which every earlier node is, and an unknown value
  counts as not text.
  - **Never text inference.** Such a host is never a candidate for chat,
    completions, embeddings or any client-dialect path (`peerFreeLocked`), and
    neither `?host=` nor `?prefer=` makes it one.
  - **A clear refusal.** A request for a model the fleet serves only that way
    is refused at once with 400, `{"error":{"type":"invalid_request",
    "code":"model_modality",...}}`, naming the modality and the nodes that
    serve it: never queued, never 503. An alias to one resolves to it ahead of
    its fallbacks and gets the same answer.
  - **Listings.** These models are left out of `/v1/models`, `/api.json` and
    `/v1/model/info` (and so is an alias to one). `/v1/fleet/capacity` lists
    them with their modality; when a name is also served as text, only the
    text hosts count toward its totals and context floor. `/mesh` badges them
    ("voice only", "image only") and offers no chat link.
  - **Contract.** Additive and omitempty throughout: `modality` on
    `ModelCapacity`, `ModelStatus`, `FleetModel` and `FleetHost`, and one
    field outside it, `error.code`. Routing allocates as before.
  - **Not yet run on the fleet.** The dashboard badge has not been checked in
    a browser.

## v2.12.2

- **The Strata pin is v0.2.15** (was v0.2.14; `STRATA_COMMIT` `c775728`).
  Upstream's 0.2.15 changes the app and the Terminal only: the engine stays
  0.1.60, the same files as 0.2.14, so the CUDA engine archive checksum
  (`STRATA_CUDA_ENGINE_SHA256`) is unchanged. This release changes no viiwork
  code, and nodes that run their own Strata image (the kv_share fork) are not
  affected.
  - **CUDA:** `scripts/build-strata-cuda-base.sh` builds the base image at the
    new commit (`strata-cuda-base:0.2.15`); the engine directory is still
    `/opt/strata/components/engine/0.1.60-linux-x86_64-cuda-cuda13`. Upstream
    published no 0.2.15 image either, and its `build.sh` still leaves
    `third_party/strata-gguf-py` out, which the script adds.
  - **gfx906:** the patch is renamed `gfx906-v0.2.15.patch`, content
    unchanged, and applies. The image compiles and the engine starts.
  - **Not run on a card.** Neither image has served a model.

## v2.12.1

- **The Strata pin is v0.2.14** (was v0.2.3; `STRATA_VERSION`, `STRATA_COMMIT`
  `09b6038`). The images `viiwork-strata` (gfx906) and `viiwork-strata-cuda`
  are built from it. Nodes that run their own Strata image (the kv_share
  fork) are not affected: this release changes no viiwork code.
  - **CUDA:** upstream had published no 0.2.14 image, so
    `scripts/build-strata-cuda-base.sh` (`make docker-strata-cuda-base`)
    builds it from upstream's `docker/build.sh` and the engine package of the
    signed update feed. It refuses any other commit than the pin and any
    engine archive but `STRATA_CUDA_ENGINE_SHA256`. The engine directory is
    now `/opt/strata/components/engine/0.1.60-linux-x86_64-cuda-cuda13`, so a
    model that uses this image changes `exe` and `lib_dirs` from `0.1.48`.
    Upstream's `build.sh` leaves `third_party/strata-gguf-py` out of its
    build context at this tag; the script adds it.
  - **gfx906:** the patch is the v0.2.3 one, unchanged, and applies. Strata
    vendors ggml now, so the build no longer takes a llama.cpp checkout; the
    old step failed on that. The image compiles and the engine starts and
    lists `qwen4exp`.
  - **Not run on a card.** Neither image has served a model. 0.2.14 reads
    prompts on Strata's own kernels on NVIDIA and AMD, and upstream says
    answers can differ from 0.2.13 in some words.

## v2.12.0

kv_share for llama.cpp (beta1) and its beta2 hardening and llama.cpp v1.0.0,
as one release; the entries below describe each part.

- **Fix: a request that takes a slot never waits on a silent peer.** Before
  a save, the node asks the replica peer what it holds. That call ran under
  the push's 30 minute limit, and a request that takes the slot waits for the
  save, so a peer that accepted the connection and never answered could hold
  a client request for that long. The question now ends after 15 s, and the
  session is served without a replica as before.
- `kv_share.peers` over a LAN address needs a secured mesh: an open mesh
  accepts a replica only from the member's mesh address (the comment in the
  options said otherwise).

## v2.12.0-beta2

- **llama.cpp v1.0.0** (b12359). The CUDA and Vulkan images are on b12375,
  the first build after 1.0 with upstream images. Every flag the engine and
  the fleet configs pass still exists; 1.0 drops only `--defrag-thold`. The
  slot file format is unchanged, so replicas saved by b11804 restore into 1.0
  and a mixed group keeps working during a rollout. On gfx906 (Qwen3.8-27B
  Q6_K, three cards), prefill is 6-8% faster; decode, slot save and restore
  and load time are unchanged.
- **Fix: a busy host's sessions are shared.** A request that claims a slot
  while that slot's save is running waits for the save, and the file is kept.
  Before, on gb1 under fleet traffic (two slots, ~18 s saves), every save was
  dropped as taken during the save. A dropped save is now logged.
- **Fix: a kv_share push ends when it stops making progress** (no byte for
  90 s, at most 30 min) rather than after a fixed 5 min, so a slow link
  finishes a large replica instead of resending it every turn.
- **Fix: a replica the engine refuses as unusable here** (another engine
  configuration) is removed instead of retried every turn, and each import
  assembles its own file, so two turns of one session no longer delete each
  other's.
- **`kv_share.peers`** maps a member's node name to the `host:port` this node
  sends that member's replicas to, so members on one LAN move replicas over
  it rather than through the tailnet.
- **Fix: no `load failed` log during a long prefill.** llama-server answers
  the load poll from the loop the prefill holds, so the poll timed out; a
  timeout while the backend has requests in flight is no longer logged.

## v2.12.0-beta1

- **kv_share for llama.cpp backends** (`llamacpp.kv_share`, off unless
  written). The node now chooses each request's slot itself and names it in
  the body (`id_slot`), because llama.cpp saves and restores by slot and no
  response says which slot ran a request. A session keeps its own slot.
  Otherwise the node takes an empty slot, then a sessionless or idle one,
  then the least recently used. Members of a group send each other a
  session's slot file after a turn, so a turn that spills to another host
  resumes warm. Slot files are split into sections, so a turn sends only what
  changed: about 600 MB of a 4 GB, 50k-token Qwen3.8-27B file. A replica is
  restored only where the model file and the state-shaping flags match the
  sender's. A receiver refuses (409) a replica stamped with other weights.
- **`kv_share.local`** (llama.cpp and Strata). The node keeps its own copy of
  every session it saves, and restores from it when the backend no longer
  holds the session: after a restart, an update or a respawn, and when more
  sessions than slots have taken the slot. A request that takes a slot
  holding another session's unsaved conversation saves that conversation
  first. Without a group, a turn is saved only once the backend is idle,
  because a llama.cpp slot save stops every other slot. `saves: lazy` saves
  only before a slot is reused and at shutdown.
- **A stopping node saves the sessions still waiting for a save** before it
  stops its backends. It gets what is left of 80 s after requests drain, and
  at least 30 s.
- On gb5 (gfx906, Qwen3.8-27B, three 35-51k sessions on two slots), turns
  after a node restart took 20-42 s against 115-203 s cold. Within one
  process, llama.cpp's own `--cache-ram` is as fast.
- **Fix: a kv_share store near `max_gib` no longer evicts a neighbour on
  every update of a large replica.** Making room counted the replica that the
  update replaces.

No wire contract changes: `id_slot` is engine-facing only, and the kv_share
endpoints are the ones v2.11.0 added.

## v2.11.4

- **The thinking rewrite no longer loses or keeps the wrong text when a
  backend escapes its think tags.** With `think: false`, the fast path that
  drops reasoning tokens inside a `<think>` block matched tags on the raw
  bytes. An engine that writes `</think>` as `\u003c/think\u003e` (any Go
  JSON encoder does) never closed the block, so the answer after it was lost.
  A `<think>` inside an open block did not reset the buffer, so a truncated
  reply salvaged text the slow path would have dropped. Keys spelled
  `"Choices"` or `"Delta"` were matched case-insensitively. The fast path now
  checks the decoded text and exact names, and leaves anything else to the
  slow path. A new test compares the two paths.
- The rewrite's chunk probe uses `encoding/json/jsontext` with one decoder
  per stream: a reasoning stream costs about one allocation per token instead
  of six (−80%), and is about 30% faster in the benchmarks. A stream without
  reasoning is unchanged.

No wire contract changes.

## v2.11.3

**FreeToken 0.2.1 and Flint.** The `freetoken` image now pins FreeToken 0.2.1,
the release that adds Flint, and Flint is tested end to end through a node on
an RTX 5090: chat, tool calls, reasoning, needles to 118k tokens, two slots with
a queue, and forwarding between nodes. `docs/models.md` compares it with
Qwen3.8-27B on the same card, on both engines.

- **FreeToken hosts publish a performance score.** The engine reports cached
  tokens only with `--enable-cache-report`, which is off by default, so the node
  dropped every sample and priced those hosts at the fleet median. The node
  now always passes the flag. It has been there since at least 0.1.3, the floor.
- **A recreated FreeToken container no longer compiles on its first request.**
  The compiled kernels land in `~/.triton` and `~/.cache/flashinfer`, and the
  compose file persisted neither: 85 s with Flint on a 5090, after the backend
  had reported healthy. With both mounted it is 1 s. **Add the two volumes from
  `docker/compose.freetoken.yaml` to an existing compose file.** The first
  request of a fresh install still compiles.
- FreeToken answers `response_format` with 400 for every model, because it has
  no constrained decoding. Use llama.cpp for a client that needs JSON mode.
- A full review of the documentation against the code: v1 keys and peer-list
  language are gone, routing is described as it has worked since v2.7, the
  `/v1/mesh/stream` and `/v1/activity` sections match the server, `viiwork.yaml.example`
  has a `cost:` block and the right Strata `parallel` rule, and kv_share is
  covered in `docs/security.md`, `docs/mesh.md` and `docs/api-integration.md`.
  Fleet tables now carry their date instead of saying "today".

No wire contract changes.

## v2.11.2

**kv_share asks about the right conversation.** v2.11.1's check asked Strata
about the conversation the session had last continued on that host. After the
client compacted its context on another host, that is an older, longer
branch: Strata answered "held", the node skipped the import, and the turn
read the whole prompt cold. Under load on two RTX 5090 hosts this was most of
the cold switches the check should have saved.

- The node now names the conversation by the replica's resume point: the
  token ids of its deepest checkpoint, as a count and an FNV-1a 64 hash, the
  way Strata names a conversation. It imports when Strata holds no
  conversation that starts there. The checkpoint, not the whole replica,
  because the replica ends in the reply as it was generated, which the chat
  template renders again on the next turn: no later conversation starts with
  all of it, and a check on the full ids would import again on every turn
  that stayed on the host.
- This needs janit/Strata `v0.2.6-kvx2`. A `v0.2.6-kvx1` build ignores the
  ids and answers as before; an older build answers 400 and the node imports
  each copy once, as v2.11.0 did.
- `engine.SessionHolder.SessionHeld` takes the ids' count and hash
  (`docs/adding-an-engine.md`). No wire contract changes.

Measured on the same two hosts (16 coding-agent sessions on 8 slots, 90
minutes, direct 10 GbE): 95.5% of 1,367 host switches warm, 3.3% partly warm,
1.2% cold. Of the 16 cold switches, 8 followed a context compaction (nothing
to resume) and 4 came before the session's first copy had reached the other
host; one was a turn the check let through, against five in an hour under
v2.11.1.

## v2.11.1

**kv_share imports a copy again after Strata has evicted it** (#1). A node
imported each replica version into a backend once and then assumed the
engine still held it, but Strata's conversation cache evicts oldest first and
says nothing about which conversation went. A session that came back after
its imported copy was evicted ran a whole cold prefill even though the copy
was on the host's disk. In the two-host runs behind v2.11.0 this was the most
common avoidable cold switch: 26-33 per run of 750-1,600 switches, at every
link speed.

- Before a session turn whose copy the backend was already given, the node
  now asks the engine how many tokens of that conversation it still holds,
  and imports again when it holds fewer than the copy. The check is read only
  and costs a lookup, not a save; it waits at most 2 s, and on a timeout or
  an error the node imports nothing, as before.
- For Strata this needs the janit/Strata `v0.2.6-kvx1` build or later, which
  adds `POST /slots/session?action=held` (and the engine's `HELD` command).
  An older fork build answers 400, and the node then behaves as v2.11.0.
- An engine says so through a new optional capability, `SessionHolder`
  (`docs/adding-an-engine.md`). No wire contract changes.

## v2.11.0

**A session's conversation follows it between hosts, now measured between
two machines.** Everything from v2.11.0-beta1 to beta3 below, plus the
cross-host test beta1 was waiting for: two RTX 5090 hosts (forge-white and
forge-black, one card each, Qwen3.8-Flash-Next on the janit/Strata
kv_share build of Strata 0.2.6, 4 slots each, a 64 GiB / 32 conversation
cache), 12 or 16 coding-agent sessions at once for 90 minutes per run, so
the hosts were full and sessions spilled all the time.

- **93-97% of host switches resume warm**, 1-2% cold. A warm switch costs
  what staying put costs (0.7-0.9 s of prefill at 50-60k tokens); a cold
  one 10-14 s. Answers after an import matched the original word for word.
- **1 GbE is enough for two hosts.** A copy takes 3.2 s over 1 GbE and
  0.55-0.81 s over 10 GbE; 10 GbE moves only 2-3 points of switches from
  partly warm to warm. kv_share used 320-450 Mb/s each way on average.
- **Give Strata a large conversation cache.** At 16 GiB / 8 conversations
  the engine evicted imported copies before their session came back and
  17% of switches were cold; at 64 GiB / 32, under 2%.
- **On a Broadcom BCM57416 (`bnxt_en`) with the AMD IOMMU on, boot with
  `iommu=pt`.** The first 1.5 GB push hung the NIC through an
  `IO_PAGE_FAULT`; with `iommu=pt` there was none in about 6,600 pushes
  (1.9 TB).
- Known: a replica is imported once per version, so a session whose
  imported copy the engine evicted since comes back cold; this is most of
  the remaining cold switches and the next fix. Fixed in v2.11.1.

## v2.11.0-beta3

- **A node that stopped cleanly could be recorded `dead` instead of `left`.**
  memberlist hands a leaving node's notice and its own dead message over last
  in, first out, so a busy receiver could see the failure first. A leave
  notice that arrives within 5 s of the dead verdict now turns it into `left`
  (and sends a leave event).
- **`/v1/metrics/stream` sent no headers until the first GPU sample**, so on
  a node without GPU telemetry an `EventSource` stayed pending forever and
  never saw its CORS header. The headers are now flushed as soon as the
  stream opens.

## v2.11.0-beta2

- **Strata is pinned at v0.2.3** (from v0.1.45), and the CUDA image now sits
  on upstream's ready-made `ghcr.io/niko1221/strata:0.2.3-cuda13` (held by
  digest) instead of compiling upstream's Dockerfile. **That image has
  upstream's 0.2 layout, so a CUDA node's `strata:` block and JSON change
  with it**: `dir: /opt/strata/terminal`, `python:
  /opt/strata/terminal/python/bin/python3`, and the JSON's `exe` and
  `lib_dirs` name
  `/opt/strata/components/engine/0.1.48-linux-x86_64-cuda-cuda13/` with
  `cwd` `/opt/strata/terminal`. With the old paths the backend dies at
  launch. Table: [docs/models.md](docs/models.md#strata-one-moe-family-across-several-cards).
  The cuda13 image needs NVIDIA driver 580 or newer. Served under viiwork on
  an RTX A4000: 46 to 53 tok/s decode once warm, the same as the kv_share
  fork.
- The gfx906 image keeps its `/opt/strata` paths. Its patch shrinks to one
  fix (two stream-priority aliases that `dflash2.cpp`, new in 0.2, needs);
  the other three are upstream or no longer compiled. It is built and its
  engine lists Qwen3.8-Flash-Next, but v0.2.3 has not yet served on a
  Radeon VII.
- **The ROCm image's llama.cpp reported "build 1"**, so a gfx906 node
  published `engine_version: b1`: the clone is shallow and llama.cpp counts
  commits. The pin is now passed as the build number. gb1 runs b11804 built
  this way and publishes `b11804`.
- **No more AppArmor denials every five seconds.** Finding a backend's
  process tree read every host process's `/proc/<pid>/stat`, which with
  `pid: host` is a ptrace read of an unconfined process: docker's default
  AppArmor profile refused it and logged a denial on every health tick (on
  every Docker node). The node now walks the tree's own
  `/proc/<pid>/task/<tid>/children` lists, falling back to the scan where
  the kernel has none.
## v2.11.0-beta1

**Headline: a session's conversation follows it between hosts
(`strata.kv_share`).** A client that sends `X-Session-Affinity` (or
`X-Session-Id`) keeps its turns on one host, where Strata's conversation cache
holds the conversation. Until now, when that host was full the turn spilled
to another one and paid a cold prefill: 41 s for 50k tokens on an RTX A4000.
With `kv_share` the members of a group keep a
replica of each other's long sessions, and a spilled turn resumes warm.
Measured on teddy, two nodes, 50k tokens: **a spilled turn took 3.5–4.5 s
instead of 42 s**, and back home 5.2 s.

```yaml
    strata:
      dir: /opt/strata
      kv_share:
        group: flash        # members that share; same model files and JSON
        min_tokens: 8192    # default
        max_gib: 32         # default: replicas this node holds
```

- **Replication.** After a turn of `min_tokens` or more the node asks its
  backend to save the session and sends it to the member the router would
  spill that session to (the next member in its rendezvous order, or its home
  when the turn ran on the spill host). Only what changed travels: the
  engine's own incremental save, about 240 MB of a 1 GB file per 50k-token
  turn (save 0.2–0.3 s, push 0.6 s at 10 Gbit/s, 2.3 s at 1 Gbit/s). The
  receiver checks the header, base, fingerprints and every chunk before it
  assembles a replica.
- **Import.** Before a session's turn on a backend, the node imports the
  replica it holds into that backend's conversation cache (about 1.5 s at
  50k), once per replica and backend launch. A stale, foreign or failed
  replica costs the import and serves the turn cold, never a wrong answer:
  Strata checks the model and config fingerprints and resumes only on a
  matching prompt.
- **Routing knows where the state is.** The entry node remembers which host
  ran each session's last turn and prices that host, and the one holding its
  replica, by what resuming costs there (its published
  `kv_share_import_ms_per_1k`) rather than by a cold prefill. So when the
  session's host is full, the turn goes to the replica host even when another
  host prefills faster.
- **Mesh.** Replicas move on the API port (`/v1/kvshare/manifest`, `/put`),
  accepted only from members under the forward rule (a signature in a
  secured mesh, the member's own address in an open one). `/v1/capacity`
  gains `kv_share_group` and `kv_share_import_ms_per_1k`, and `/v1/status`
  a `kv_share` block of push, put and import counts. All additive and
  `omitempty`: an older member simply shares nothing.
- **Requirements**, refused at start when unmet: the janit/Strata
  `kv-export-0.2` build (upstream 0.2.3.1 plus the session save and import
  endpoints; upstream has neither), `slot_save_path` in the model's JSON on a
  disk the node can read and write (not tmpfs), the conversation cache on,
  and **one card per backend**: Strata saves no layer-split session, so the
  multi-card gfx906 backends cannot share yet. `kv_share.dir` must be new or
  empty; the node claims it with a marker and refuses one holding anything
  else. [docs/models.md](docs/models.md#sharing-sessions-between-hosts-kv_share).
- **What it looks like on RTX A4000s** (teddy: two viiwork nodes, one A4000
  16 GB backend each, Qwen3.8-Flash-Next IQ3_XXS, a 50k-token conversation):

  | | time |
  |---|---|
  | Spilled turn, cold prefill (no kv_share) | 41–42 s |
  | Spilled turn, replica imported | 4.5 s (3.5 s from a delta-built replica) |
  | Same session back on its home host | 5.2 s |
  | Save after a turn, incremental / full | 0.24–0.33 s / 0.60 s |
  | Data per turn, incremental / first full push | ~230 MiB / 954 MiB |
  | Push of one delta, 10 Gbit/s / 1 Gbit/s | 0.6 s / 2.3 s |
  | Import into the conversation cache | 1.1–1.5 s |

  The two nodes shared one machine, and the link speeds are a shaped
  loopback (`tc`), not a real network.
- **Beta because:** it has not yet run between two machines, and warm
  routing with three hosts of different speed is unit-tested only. **Coming
  next: the cross-host test on two RTX 5090 hosts over 10 GbE**, which
  replaces the shaped numbers above with a real link. It is off unless
  written.

Also in this release:

- **llama.cpp b11804** (was b11718), images and the Mac download on the same
  build. It fixes a wave64 reduction in `mul_mat_id` (#30836, MoE models on
  gfx906), stops the server restoring an SWA checkpoint from an unrelated
  earlier prompt (#30666), and fixes a race in CUDA's vector flash attention
  (#30573); Qwen3.8-Flash-Next decodes about 3% faster on CUDA (#30602).
  #27148's fix is still not merged: keep `--no-cache-idle-slots` and
  `--cache-ram 0`. Not yet served under viiwork on gfx906.
- **FreeToken 0.2.0** (was 0.1.3, still the floor). viiwork's command line is
  unchanged. Before rebuilding a host: a Qwen3.5 / 3.6 / 3.8-27B FTW from an
  older build loads and **answers wrongly** until reconverted with
  `ft checkpoint`, and `moe_backend: auto` no longer picks `hybrid`.
  [BUILDS.md](BUILDS.md).
- **FreeToken: `FREETOKEN_API_KEY` in `models[].env` is refused.** The
  model's env is applied after the engine's own, so v2.10.3's clearing of
  an inherited key could still be undone there, keying the backend against
  the node's probes and forwards. `engine.Spec` carries `models[].env` so
  an engine can refuse a variable it clears.

## v2.10.3

- **llama.cpp b11718** (was b11609; images b11610). The ROCm image, the
  published CUDA and Vulkan images and a Mac's download are on one build
  again. Kolibri-1 is upstream (#30673) and needs no patched build. Served
  under viiwork on Radeon VIIs (Qwen3.8-27B at 98k with MTP and the fleet's
  cache flags, granite-4.2-8b, translategemma) and on RTX A4000s: same
  answers, tool calls and a 64k needle; on the A4000s prompt reading and
  decode are even with b11610. #27148's fix is still not merged: keep `--no-cache-idle-slots`
  and `--cache-ram 0`.
- **Strata v0.1.45** (was v0.1.44.1). The gfx906 build fails to link as
  released: `moe_fused_iq.cu`'s HIP path calls the gfx11 F16 prompt kernels,
  whose unit only the generic HIP build lists. The patch gives the gfx906
  build that unit too; its kernels are never reached without
  `STRATA_PF_F16=1`. Served under viiwork on five Radeon VII-class cards
  (one an MI60): chat, tool calls, JSON mode and a 104k needle read at
  959 tok/s. On an RTX 5090 also images, the 104k needle at 3,507 tok/s
  (was 3,411) and eight requests at once with no respawn.
- **vLLM v0.32.0** (was v0.31.0). The command line viiwork generates, the
  health probe, slots from `/metrics` and the usage strip are unchanged.
- **FreeToken: an inherited `FREETOKEN_API_KEY` is cleared for the backend,
  and `--api-key` in `args` is refused.** FreeToken's main branch reads the
  variable when the flag is absent and then keys every route but `/health`,
  which would turn the node's own probes and forwards into 401s. A key set
  in the model's `env:` still reaches the backend. The pin stays 0.1.3.

## v2.10.2

- **Go 1.27.2.** It fixes vulnerabilities in `net/http` (HTTP/1 connection
  desync after a 2xx CONNECT, and several HTTP/2 server bugs), `net/textproto`
  (a MIME header memory-limit bypass) and `crypto/tls`, which govulncheck
  found reachable from the node. golang.org/x/net, sys, sync and term move
  with it.
- **llama.cpp b11609** (was b11371). The ROCm image and a Mac's download use
  b11609; the published CUDA and Vulkan images sit on b11610, the next build
  with upstream images. The server reports a model's modalities on
  `GET /models`, a request that pins a busy slot leaves it alone, and a
  CUDA/HIP flash-attention race is fixed. The prompt-cache fix for #27148
  (PR #27624) is still not merged: keep `--no-cache-idle-slots` and
  `--cache-ram 0`.
- **Strata v0.1.44.1** (was v0.1.42). Faster decode on several NVIDIA cards,
  an answer no longer comes back empty when the prompt quotes `</tool_call>`,
  a tool call written as fenced JSON is recovered, and a client that leaves
  while its images are prepared is cancelled at once. The gfx906 build of
  v0.1.44.1 fails as released; the patch gains two fixes (a HIP define for
  the new NVFP4 W4A4 kernel, two cuBLAS aliases for the Qwen3.6 engine). It
  builds; it has not served on a Radeon VII.
- **An HTTP/1 response body is no longer drained by hand.** Since Go 1.27
  `Close` drains what is left in the background, at most 50 ms or 256 KiB,
  so a connection is reused. The proxy's drain of a 429 or 503 before a retry
  had no bound and held the retry up while it ran; it is gone, as are the
  engines' probe drains. A test pins that capacity polls keep one connection.

## v2.10.1

- **An image request pinned to a node that reads no images is told about
  that node.** With `?host=node-b`, the 400 now reads `model "<name>" does
  not read images on host "node-b"`. v2.10.0 said "on any node" there,
  which was wrong whenever another node did read images. The status, the
  type and the unpinned message are unchanged.

## v2.10.0

**Image input: a request with a picture goes to a backend that reads pictures, and a client can see which models do.**

- **`models[].llamacpp.mmproj`** names a llama.cpp model's vision projector
  (an absolute path to its GGUF) and becomes `--mmproj`. A file that is not a
  projector is refused at start with the field named. A `--mmproj` in `args`
  still works; write one or the other.
- **A node says whether a model reads images.** A new `images` field on
  `/v1/capacity`, on each model of `/v1/status` and `/v1/cluster`, and on each
  model and host of `/v1/fleet/capacity`. llama.cpp answers from what the
  backend was started with, Strata from its own `/health`. vLLM and FreeToken
  do not answer yet. The field is absent when a node cannot say, and absent
  never means no.
- **A chat request with an `image_url` part is routed by that answer.** It
  goes to a host that says yes. When no host says yes it goes to hosts that
  cannot say, which is every host on an older version, so a mesh that worked
  before works the same. When every host that serves the model says no, the
  client gets a 400 at once: `model "<name>" does not read images on any
  node`. Until v2.10 that request reached an engine and came back as the
  engine's own 400 or 500.
- **The pin, the preference list and sessions follow the same rule.**
  `?host=` naming a node that reads no images is the 400; a preferred node
  that reads none is passed over; a session's image turns go to its host
  among those that read images.
- **Discovery.** `/api.json` lists `image` among a model's inputs, and
  `/v1/model/info` sets `supports_vision`, when a host with slots says yes.
- **The setup wizard** serves a model with its projector when the two are
  alone in a directory, counts the projector in the card plan and says so.
- **Mixed versions.** An older node ignores the field and routes an image
  request as it always did, so during an upgrade an image request that enters
  through an older node can still reach a backend that refuses it. Upgrade
  the nodes clients call first.
- **Not changed.** The request limit is 32 MB, images included. The prompt
  history shows a request's text and leaves its images out.

**Energy per client: a node can say how much of its models' energy went to each named client.**

- **A client is named by its source address** in a new `clients` section
  (`factory-a: [100.64.0.10]`), on the nodes clients call. The name travels
  with a forward in `X-Viiwork-Client`, which a node accepts only on a forward
  it has verified and removes from anything else, so a client cannot name
  itself once every node that clients call is on v2.10 or later. A node still
  on v2.9.x does not strip the header from a client's request and copies it
  onto its signed forward, which a v2.10 node honours: add `clients` only
  after that upgrade.
- **A model's energy is split by busy slot-seconds.** Baseline is not shared
  out, and a model that draws power with no request running is recorded
  against nobody. For every model and minute the clients' shares add up to
  the model's attributed energy.
- **`client_energy` on `/v1/status` and `/v1/cluster`**: cumulative
  watt-hours, busy seconds and tokens per client, with this node's own draw
  over the last minute and its 24-hour and 30-day sums. The counters are per
  node. There is no mesh total: a sum over machines that are switched off and
  on would go down.
- **Four new files beside the energy store's own**: `client-minute.ring`,
  `client-hour.ring`, `clients.txt` and `client-totals`. The existing files
  and the `VIIWENG1` magic are unchanged, and the new files are created only
  when a client is first named.
- **Off unless asked for.** With no `clients` section on any node, nothing is
  labelled, recorded or published, and a node serves the status it served
  before. `energy.clients: false` keeps one node out. `clients_reload: true`
  applies a changed section on reload; without it the change waits for a
  restart.
- **During an upgrade the figures are low, never high.** A node on an older
  version records nothing per client, and an older entry node sends no name of
  its own, which the receiver counts as `other`, but passes one a client sent.
- **Known limits.** A request to a pipeline is counted as `other`, because the
  pipeline's steps call back into the node from its own address. In an open
  mesh any process on a member machine can name itself, which affects
  accounting only.

## v2.9.2

**The status names each model's engine for people and says which version of it the machine runs.**

Two new fields on every entry of `models[]` in `GET /v1/status`, and so on
every `members[].status.models[]` of `GET /v1/cluster` and of the pushed
`/v1/mesh/stream` snapshots. Nothing else on the wire changed, and no request
parameter is needed to get them:

```json
{ "name": "some-model-27B", "engine": "llamacpp",
  "engine_name": "llama.cpp", "engine_version": "b11371",
  "slots": 2, "busy": 1, "queued": 0, "ctx": 49152 }
```

- **`engine`** is what it was: the stable id (`llamacpp`, `vllm`,
  `freetoken`, `strata`). Key and group on it. It never changes spelling.
- **`engine_name`** is the name to show: `llama.cpp`, `vLLM`, `FreeToken`,
  `Strata`. A string, present on every model a v2.9.2 node reports, parked
  models included. Each engine declares its own name in its own package
  (`engine.DisplayNamer`, which the conformance kit now requires of a new
  engine), so a reader needs no table of names and a new engine brings its
  name with it. For an id the node has no engine for, it is the id.
- **`engine_version`** is the version of the engine that machine runs, in the
  engine's own spelling: a llama.cpp build as `b11371`, a vLLM release as
  `0.31.0`. It is the value `GET /v1/update` reports under `engines` for that
  engine, now in the cluster snapshot, so a reader no longer needs one call
  per machine. A string, or **absent**. It is absent:
  - for an engine that cannot report a version (FreeToken, Strata);
  - when the engine's binary could not be run or printed no version;
  - for the first moments after a node starts, until the node has read it
    (about as long as the engine's `--version` takes; vLLM's is the slowest);
  - when what the engine printed is not a plain version. Only letters,
    digits and `. + _ -`, at most 40 characters, are published, because what
    an engine prints after its number can be a path or a host name, and a
    status is shown on public dashboards.

  Absent is "cannot say". It is never `""` and never a guess.
- **How to read them.** Show `engine_name` where there is one and `engine`
  where there is not, then `engine_version` where there is one:
  `llama.cpp b11371`, `Strata`, or `llamacpp` from a node older than v2.9.2,
  which sends neither field. A mesh of mixed versions needs no other rule.
- **Ask a v2.9.2 node.** `/v1/cluster` is one node's view: the node that
  answers decodes every member's status and sends it on, and a node older
  than v2.9.2 does not know the two fields, so it drops them for every
  member, the v2.9.2 ones included. During a rollout, read the cluster from a
  node that is already on v2.9.2 (`members[].status.ver` of the member named
  in `view`), or expect the fields to be missing until the answering node is
  updated. `/v1/status` of a v2.9.2 node always carries them.
- **When the values change.** The node reads its engines' versions once,
  in the background, when it starts (before v2.9.2: on the first
  `GET /v1/update`). Building a status never runs or waits for a process.
  The version is per engine and per process: a node that swaps its engine
  restarts to do it, and reports the new version after that restart. A model
  of an engine the node did not run at start, added by a reload, has no
  `engine_version` until the node restarts, and two models of one engine
  with different binaries both report the first one's version.
- `/v1/capacity` and `/v1/fleet/capacity` are unchanged: they carry `engine`
  only.

## v2.9.1

**Engine pins: Strata v0.1.42 and vLLM v0.31.0, and more than one slot per Strata backend.**

- **Both Strata images build Strata v0.1.42** (`docker/pins.env`, commit
  `61b3fb5d`). Since v0.1.40.1 upstream fixes a deadlock with more than one
  request waiting on a slot, evicts old conversation-cache entries instead of
  dropping a snapshot, and runs one pipeline group per GPU for batched
  requests. `/slots`, the defaults the node assumes and the JSON keys it
  checks are in v0.1.42 as in v0.1.41.
- **v0.1.42 served under the node on CUDA**, on an RTX 5090 and on two RTX
  4090 in a layer split, IQ3_XXS at 262,144 context, from images built on
  each machine: one to six slots, prompts up to 87,000 tokens, no failed
  request and no respawn. Against v0.1.40.1 on the RTX 5090 with one slot, a
  request alone decoded at 227 tokens per second where it had 207, and
  prompts were read as fast as before (4,060 tokens per second at 87,000
  tokens). **The gfx906 image builds at v0.1.42 and has not served a model
  on a Radeon VII**: what is measured on Radeon VIIs below is v0.1.41.
- **What more slots cost and buy, measured at v0.1.42.** Every slot keeps the
  model's full `context`. On the RTX 5090 each slot after the first took
  about 1 to 2 GiB of VRAM from the expert cache (24.4 GiB with one slot,
  20.6 with four) and 3 to 7 GB of RAM, and prompts were read about 25%
  slower with any number above one; on two RTX 4090 about 10% slower. Four
  short requests at once, four slots against one: all four started within 2
  seconds instead of the last waiting 6 to 7 for its turn, each decoded at
  about 53 tokens per second instead of about 200, and the total was the
  same within 15% (184 against 195 tokens per second on the RTX 5090, 186
  against 165 on two RTX 4090). Two and three slots gave less in total than
  either one or four on both machines. Four prompts of 7,000 tokens at once
  finished later with four slots than with one on the RTX 5090.
- **The gfx906 patch is down to one fix** (`docker/strata/gfx906-v0.1.42.patch`):
  the two stream-priority aliases. Their one use is compiled out of a HIP
  build, and the engine was seen to compile for gfx906 without the patch as
  well as with it; it stays for this release. The checkpoint copy on a
  stream of the saving thread's own, the fix for `saving a checkpoint part
  failed`, is upstream in v0.1.42, and the two compile fixes v0.1.40.1 needed
  are upstream since v0.1.41.
- **On NVIDIA two new upstream defaults change answers slightly**, on a
  backend of one GPU or a layer split whose experts do not all fit in VRAM
  and that has one slot: missed experts ranked 7th or lower are skipped
  (upstream measured 13 to 16% faster decoding), and on one GPU the PCIe
  share is set from what the CPU measures in the first decode windows.
  `"STRATA_ROUTE_TAIL_SKIP": "0"` and `"STRATA_PCIE_FRAC_DEFAULT": "old"` in
  the JSON's `env` block restore v0.1.41's answers. Neither applies on AMD
  or with `"parallel"` above 1.
- **`"replicas"` in the Strata JSON is not checked.** Upstream's new opt-in
  runs several engines on card groups behind one server; the node has not
  been run against it, so leave it unset.
- **Served at v0.1.41 on Radeon VIIs under the node**, five cards (four
  Radeon VIIs and an Instinct MI60 in one layer split), IQ3_XXS at 262,144 context: loaded in
  five minutes, a 76,087-token first prompt after the load read at 885 tokens
  per second and answered correctly, the next turn reused the cache (2.3
  seconds to the first token), a tool call and streamed reasoning, 34 to 42
  tokens per second generated, no respawn.
- **The CUDA image served at v0.1.41** on two RTX 4090 at 262,144 context: a
  76,087-token prompt read at 6,482 tokens per second, about 200 tokens per
  second generated, cache reuse and a tool call. **Build it with BuildKit,
  on the machine that runs it** (`BUILDS.md`): Docker's legacy builder skips
  the step that compiles the engine and reports success, and the engine is
  now compiled for the building machine's CPU. On one NVIDIA GPU upstream
  lets the CPU take part of a short prompt, which changes the last bits of
  an answer; `"STRATA_PREFILL_CPU_SHARE": "0"` in the JSON's `env` block
  turns it off.
- **A Strata model can have more than one slot.** `models[].parallel` from 1
  to 8, with the same `"parallel"` in the Strata JSON. v0.1.41 lists its
  batch slots on `/slots` where earlier versions listed one whatever the
  file said, and the node publishes the count it finds there: the engine
  runs fewer slots than asked when they do not fit in VRAM. Each slot has the
  model's full `context`. A request that runs alone is decoded outside the
  slots, so the node's own count of requests in flight is what marks that
  slot taken. On an older Strata such a model publishes one slot. Measured
  with two slots on two RTX 4090: two requests at once generated 85 to 90
  tokens per second each, against 120 to 200 for one alone, and a third
  waited at the node. Two long prompts are still read one after the other,
  and a slot's decoding pauses while another's prompt is read: on five
  Radeon VIIs under agent traffic, two slots per backend dropped requests
  to between 1 and 7 tokens per second, where one slot gave 16 to 40.
- **vLLM v0.31.0** (`VLLM_VERSION`). The image's `vllm serve` still takes
  every flag the node generates, and none is in upstream's list of removed
  or renamed options. It has not served a model on a fleet host.
- llama.cpp stays at b11371 and FreeToken at 0.1.3, which is still upstream's
  latest.

## v2.9.0

**A request can name the machines it would rather run on.**

- **`?prefer=node-a,node-b`** on an inference endpoint names nodes in order of
  preference. The first one with a free slot for the model runs the request,
  ahead of performance routing and of session affinity; when none of them has
  room the request routes exactly as it would without the list, and a queued
  request walks its list again each time a slot frees. Unlike the `?host=`
  pin it never fails a request: an unknown name, a host that is off or one
  that is full is passed over. A malformed value, or more than eight names,
  is `400`.
- **`X-Viiwork-Prefer`** carries the same list for a client that can set a
  header but not a query parameter. The parameter wins when both are present,
  `?host=` wins over both, and the header is not sent on to a member or an
  engine.
- A session that ran elsewhere while its preferred host was full moves to
  that host on its next turn and reads its prompt there again; send no list
  with a session whose cache matters more than the machine.

## v2.8.3

**Strata v0.1.40.1, and the Radeon VII checkpoint failure fixed.**

- **Both Strata images build Strata v0.1.40.1** (`docker/pins.env`). Upstream
  rewrote its git history on 2026-10-06, which moved every tag: the v0.1.39
  commit that v2.8.0 to v2.8.2 pin is no longer what the tag names, so
  `make docker-strata` of those versions refuses to build.
- **`saving a checkpoint part failed` is fixed in the gfx906 image.** It was
  the first long prompt after a load, on a backend of more than one card.
  The engine saves a checkpoint every 16,384 prompt tokens with a copy on the
  default stream, while another thread is still capturing its prompt graphs.
  CUDA lets that through; the ROCm runtime refuses it (`operation would make
  the legacy stream depend on a capturing blocking stream`), and the refusal
  invalidates the capture as well. The image's gfx906 patch makes the copy on
  a stream of the saving thread's own. On nine Radeon VIIs, v0.1.40.1 without
  the fix failed that prompt two times in two; with it, seven cold first long
  prompts were read (41,000 to 47,000 tokens, six of them three at once on
  three backends), and a 200,244-token prompt at 837 tokens per second.
- **v0.1.40.1 does not compile for gfx906 as released.** The patch carries
  three more fixes for that ([BUILDS.md](BUILDS.md)); the two v0.1.39 needed
  are upstream.
- **The 30-second warm-up stays at its default** and still does not matter to
  this failure; `strata: {warmup: 0s}` turns it off.
- **The CUDA image served at v0.1.40.1** on three RTX A4000 at 262,144
  context: a 200,244-token cold prompt read at 2,527 tokens per second, a
  41,221-token first prompt after the load at 2,474, 57 to 74 tokens per
  second generated, cache reuse, streamed reasoning and a tool call, with no
  respawn. It needs no patch.
- **Measured, no pin change:** llama.cpp b11451 against the pinned b11371 on
  two Radeon VIIs (Qwen3.8-27B, 98,304 context): the same answers, tool call
  and cache reuse, the same decode speed, prompt reading 200 against 208
  tokens per second at 41,000 tokens. Nothing to gain; the pin stays.

## v2.8.2

**Fixes from a six-lens review** of the tree, mostly of what v2.7 and v2.8
added: security, error handling, type safety, performance, architecture and
simplicity. No new keys; nothing to change in a config.

- **Routing: a host can no longer publish a prefill rate of zero.** When most
  long prompts in a host's window answered within its overhead, the fitted
  rate was zero, was published as 1 ms per 1,000 tokens and was saved as the
  host's baseline. Every other node then predicted that host an order of
  magnitude faster than any other for a long prompt and sent it all of them.
  Such a window now measures no rate, a saved baseline without one is dropped
  at start, and a peer's score with a negative overhead is not used.
- **Routing: a request that waited in the queue keeps its session.** The
  queue dropped the session header's key and the prompt's size, so on a busy
  fleet a session's turn went to whichever host the choice fell on, onto a
  cold prompt cache.
- **Routing: a think block that is generated and held back is not counted as
  prompt reading.** With `think` off, a llama.cpp model's `<think>` block is
  suppressed; the performance sample ran to the first byte the client saw,
  so a model that reasons made its host look slow at reading prompts.
- **Updates: `viiwork update` no longer stops on two refusals that are not
  failures.** A host with a model still loading (after a crash, a rollback or
  a restart, or in a Strata warm-up) is asked again until the model is
  healthy, for up to 30 minutes, and a host another rollout already put on
  the release counts as done. Both used to end the rollout with
  `activate failed: HTTP 409` and the fleet on two versions.
- **Updates: parking or removing a model during a release's confirmation
  window no longer rolls the release back.** The confirmer waited for that
  model's backends, which were gone on purpose, until the deadline.
- **Updates (Mac):** the record of the CLI a node installed is written before
  the binary is put in place. A failure between the two made the next start
  read the new launcher as an out-of-band install and forget every staged
  release.
- **`POST /v1/models/down` and `up` refuse a body that names no models by
  accident.** No models means every model, so `{"model": "x"}`, a list or
  `null` parked the whole node. `{}` and no body still mean every model;
  `viiwork down` and `up` always sent the right key.
- **`viiwork up` after editing a Strata JSON drops the model's saved
  performance baseline**, as the documentation said it would. Only a reload
  or a restart did.
- **An engine process no longer inherits the node's secrets.** The mesh
  secrets, `ENTSOE_API_KEY` and the BMC password are taken out of the
  environment a backend starts with. A model that needs one of those names
  sets it in its own `env:`.
- **A Strata backend that stops answering ready during its warm-up** no
  longer shows `warming up` while it is not loaded.
- **`perf.json` is written when a baseline's values change, and otherwise at
  most every ten minutes.** A busy node rewrote it, with two fsyncs, every
  minute.
- **Docs:** routing by measured speed, the session headers and the `routing`
  keys ([mesh.md](docs/mesh.md#routing),
  [configuration.md](docs/configuration.md#routing-routing)); the score,
  `parked`, `output_tokens`, `gen_ms` and the park endpoints
  ([api-integration.md](docs/api-integration.md)).

**A correction to v2.8.1.** The 30-second Strata warm-up does not prevent
`saving a checkpoint part failed`: under v2.8.1 a backend that had been ready
for five minutes still failed its first long prompt that way. The cause is
inside Strata v0.1.39 and is still not known. The wait stays, as it costs 30
seconds per load, but it is not a workaround; `strata: {warmup: 0s}` turns it
off.

## v2.8.1

**A Strata backend waits 30 seconds after loading before it takes work.**

- **`strata: {warmup: 30s}`** is the new key, with that default; `0s` turns
  the wait off and `10m` is the most it accepts. A backend whose model has
  loaded shows phase `warming up`, stays in `starting`, takes no request and
  keeps its place in the load gate until it has answered ready for that long
  without a break. The wait counts against `startup_timeout`, and it applies
  to every start of a backend, respawns included.
- **Why:** on Radeon VIIs with Strata v0.1.39, a long prompt that reached a
  backend within 30 seconds of its `/health` saying loaded failed at its
  first checkpoint (`saving a checkpoint part failed`), the request ended in
  an error and the backend had to load again. That happened three times; a
  backend whose first long prompt came later read it. The cause inside Strata
  is not known, so this is a wait and not a fix.
- **For engine authors:** the wait is an optional capability,
  `engine.WarmUpper` ([adding-an-engine.md](docs/adding-an-engine.md)). No
  other engine declares one, so nothing changes for them.
- **Measured, no code:** with three Radeon VIIs per backend the whole KV cache
  of a 262,144-token context fits on the cards, and leaving `--kv-resident`
  out of the Strata JSON raised three coding sessions' total output from 37
  to 60 tokens per second ([models.md](docs/models.md#strata-one-moe-family-across-several-cards)).

## v2.8.0

**A fourth engine: Strata.** `engine: strata` runs
[Strata](https://github.com/Niko1221/Strata) (Qwen3.8-Flash-Next, its layers
split across a backend's cards) as an ordinary model on the mesh.

- **`models[].path` is Strata's own JSON config**, written by the operator or
  by upstream's `setup.py`. One file serves every backend of the model: the
  node passes host, port and cards as flags. The model's block is
  `strata: {dir: <the Strata checkout>, python: python3}`.
- **A backend refuses to start when the file disagrees with the node**, and
  the error names the key: the model's name must be `model_name` or one of
  `aliases`, `--max-context` in `args` must equal `context` and be written as
  two arguments (Strata does not read `--max-context=N`), and `parallel`,
  `lazy_load`, `idle_unload_s` and `api_key` must be off. The file is read at
  launch; after editing it, `viiwork down` and `up` the model.
- **`parallel` must be 1.** Strata v0.1.39 reports one slot whatever its own
  `parallel` says.
- **Cards:** on Radeon the engine numbers them inside the node's pin; on
  NVIDIA it passes the real card numbers, because Strata's server sets
  `CUDA_VISIBLE_DEVICES` itself.
- **A streamed reply is passed through as the server sent it**: reasoning in
  `delta.reasoning_content`, the answer in `delta.content`, whatever `think`
  says. The `/chat` page shows the reasoning as it arrives, and a client that
  does not know the field ignores it. The plain (non-streamed) reply drops
  the reasoning, and other engines keep the rule they had.
- **Editing a Strata JSON drops the model's saved performance baseline**, as
  an `args` change does: the pack, KV format and layer split that decide its
  speed live in that file. The file is read again at start and on reload.
- **Images:** `make docker-strata` (gfx906, with the two-line HIP compile fix
  v0.1.39 needs) and `make docker-strata-cuda` (on upstream's own image).
  Serving was verified on ten Radeon VIIs, and the CUDA image on three RTX
  A4000 at the model's full 262,144-token context: a 258,663-token cold
  prompt answered in 88.5 s, and four minutes each of steady load, growing
  sessions and overload on one slot gave no error other than the 429 an
  overfull queue is meant to return. A killed backend was respawned and
  serving again in 23 s.
- Known limit: Strata's server ends a streamed reply by closing the
  connection, so a stream cut short by a backend that died ends cleanly
  instead of as an error. A complete stream ends with `data: [DONE]`.

**The `/prompt` page shows the reply's size and average tok/s**:
`296 tokens · 57.5 tok/s`, measured from the first generated token to the
end, thinking included even when the reasoning is not sent. Where the node saw
no first token (a plain reply, or a request another node executed) the rate is
over the whole request and says so.

**Engine pins: llama.cpp b11371 and vLLM v0.30.0.** b11371 replaced
`--no-mmap` with `--load-mode none`; the node reads the binary's `--help` and
generates whichever the binary takes.

- An operator's own `--no-mmap` in `args` is passed as `--load-mode none` to a
  build that no longer reads `--no-mmap` (b11371), instead of letting the
  backend exit at argument parsing.
- Respawns that ask about one binary at the same moment share one `--help`.
- A `--help` that cannot be read is not remembered: the binary is asked again
  after 30 seconds, and until then the operator's flags are left as written.

**Thinking**

- A plain reply whose answer is a tool call no longer carries the model's
  reasoning in `content` beside the call.
- Keep-alive comments from a backend are flushed to the client as they arrive
  while thinking is suppressed.

**Fixed**

- A backend whose server writes JSON with a space after the colon (a Python
  server, Strata among them) never marked a first token, so its host never
  earned a performance score.

**Changed**

- `memberlist` v0.7.0.
- For engine authors: `enginetest.Case.NameInConfig`, for an engine whose
  server takes the model name from a config file, and two optional
  capabilities, `ReasoningSeparator` and `PerfKeyer`
  (`docs/adding-an-engine.md`).
- For API consumers: `PromptEntry` gains `output_tokens` and `gen_ms`, both
  omitted when not known.

## v2.7.2

**The host's `viiwork` CLI follows the release.** `viiwork update` moved the
node but left the CLI on the PATH behind, so an old one lacked newer commands
(`down`, `up`) and asked for an older confirmation phrase.

- **Docker install made by `viiwork init`:** after the node confirms a
  release, the engine helper installs its own verified copy of it at the
  binary path `install.json` records, and nowhere else. It now checks what the
  file's `--version` reports, not its own version, keeps the old file as
  `viiwork.prev` (was `.bak`), and leaves the CLI and `.prev` untouched when
  the release fails to verify.
- **Mac install made by `viiwork init`:** the CLI is the LaunchAgent's binary.
  When a release confirms, the node installs that staged release there itself
  and records it (`releases/cli.json`), so the next start keeps the state and
  a rollback still runs, instead of treating the new file as an out-of-band
  upgrade.
- **`viiwork update cli`** does it by hand on any host with updates set up:
  it asks the local node which release it runs, verifies that release's
  `viiwork` from the state directory against the signed release with the
  stager's own code, and replaces the running CLI (or `--to PATH`) in one
  rename, keeping `<path>.prev`. `--dry-run`, `--state-dir`. Run it with
  `sudo` where the CLI is root's.
- Every path only ever moves the CLI forward.

## v2.7.1

**`viiwork down` and `viiwork up`: free a host's GPUs without leaving the mesh.**

- **`viiwork down [model...]` parks this machine's models**, every configured
  one or those named. The node stops admitting requests to them, gives the
  ones in flight `health.respawn_grace`, then stops their engines. It stays in
  the mesh: dashboards, `viiwork top` and routing to other hosts keep working,
  and members send those models elsewhere.
- **`viiwork up [model...]` loads them again** from the running config through
  the load gate and returns once they are loading.
- Parking lasts until `viiwork up` or a restart, and survives a reload. A
  parked model shows as `down` in `viiwork top` and on `/mesh`, and as
  `parked: true` with no backends on `/v1/status` (additive, `omitempty`).
- Do not run `down` while `viiwork update` waits for this host to confirm a
  release: the parked model's backends never come back, so the update rolls
  back.
- `stop`/`start` take the whole node out of the mesh; `down`/`up` only its
  models. Both new commands reach the node and load the mesh secret exactly
  as `viiwork update` does; the node authorises them like alias writes
  (`POST /v1/models/down`, `/v1/models/up`).

## v2.7.0

**Routing follows measured speed, and a session stays on its warm cache.**
Everything from v2.7.0-beta1 to beta5 below, plus one fix found in the last
test.

- Every host measures its own time to first token and publishes it in
  `/v1/capacity`. Routing picks by predicted speed among hosts with a free
  slot (`routing.performance`, default on; `false` is the old routing).
- Hosts within 1.25× of the best count as equal. Among them a session's turns
  go to one host, chosen the same way from any entry node, and inside that
  host to one backend.
- Scores are fitted by medians, so one slow request or a host's mix of short
  prompts does not set its score.
- The prompt history records coding-agent turns: their tool results as the
  prompt, their tool calls as the output.
- Everything from v2.6.2: parallel staging and `--parallel N` waves for
  `viiwork update`.

**New since beta5: a session follows its host before any score exists.** A
fresh start, or a change to a model's flags, drops every host's score. With no
score anywhere, routing fell back to local-first and ignored the session, so a
session's turns crossed hosts until the scores came back. Now a session goes to
its own host among those with a free slot, the same host it gets once scores
exist. A request without a session is still served locally first.

**Measured on two identical hosts** (gb2 and gb3, four Radeon VII pairs each,
16 coding-agent sessions entering through gb2, 28 minutes):

| | mean TTFT | p90 TTFT | prompt cache hits | turns that moved host / backend |
|---|---|---|---|---|
| beta3 | 25.0 s | 75.0 s | 82.9% | 12% / 7% |
| beta5, once both hosts had scores | 13.8 s | 18.4 s | 94.7% | 4–8% / 0% |
| one host alone, 8 sessions | 13.7 s | 34.3 s | 92.7% | — / 4% |

With scores, two hosts carry twice the sessions at the speed one host gives
half as many. Beta5's first fifteen minutes, before either host had a score,
looked like beta3; that is the fix above.

## v2.7.0-beta5

**A session stays on its warm cache, across hosts and inside one.** A test on
two identical hosts, gb2 and gb3, had 16 coding-agent sessions all entering
through gb2. 12% of turns crossed to the other host and 7% moved to another
backend on the same host, and nearly all of those turns started on a cold KV
cache. Mean time to first token was 25.0 s, against 13.7 s for 8 sessions on
gb2 alone.

- **The session's host comes first.** In beta3 and beta4 the entry node served
  any request it had a free slot for, before looking at the session. Any free
  slot on gb2 pulled back a session whose cache was on gb3. Now a request with
  `X-Session-Affinity` or `X-Session-Id` goes to its session's host in the
  band, this node included. A request without a session is served locally if
  this node is in the band, as before.
- **A session keeps its backend.** Inside a node, the backend used to be the
  one with the most free slots. Now a session returns to the same backend
  while it has a free slot, chosen the same way as the host. A forwarded turn
  carries the session too, so it lands on the same backend on the receiving
  host.

**Scores are steadier.** Two identical hosts published 2.1 s and 5.1 s of
fixed overhead, and on another host one slow request became the score.

- **A short prompt's prefill is not overhead.** Overhead was the median time
  to first token of prompts under 512 uncached tokens, prefill included: up to
  3.5 s on a Radeon VII pair. Each sample's own prefill is now taken off, and
  overhead and rate are fitted against each other.
- **Medians, and enough samples.** The rate is a median rather than a ratio
  of sums. The window's overhead needs at least three short samples, and only
  five long samples replace the saved baseline. A single 130 s request no
  longer sets a host's score.

**The prompt history shows what a turn added.** For a coding agent's turn the
prompt page showed the original task, the same on every turn. It now shows
the turn's new input: each tool result, labelled with the tool it answers,
and any user message sent in the same turn. A chat turn still shows its user
message.

## v2.7.0-beta4

**The prompt history records coding-agent turns.** Requests from agent
clients such as pi opened to an empty prompt page.

- **Prompt text from content parts.** pi sends every user message as an array
  of content parts rather than a plain string. The prompt history read only
  strings, so it stored no prompt for these requests. It now joins the parts'
  text. Image parts contribute nothing.
- **Tool calls are kept as output.** Most agent turns answer with tool calls
  and no text, so they left no output either. Tool calls are now recorded, one
  per line as `name arguments`, both from streamed and whole responses. When a
  response carries more than text, the output labels its parts
  `[reasoning]`, `[answer]` and `[tool calls]`; a plain text answer reads as
  before.
- **The `/mesh` prompt link names the backend.** A finished request's link
  carried "Qwen3.8-27B/0 done (1m23.272s)" as its destination. It now keeps
  the destination from the request's start.

## v2.7.0-beta3

**Performance routing keeps a session on one host.** An A/B on the fleet
with 8 coding-agent sessions, routing by speed off and on, split two ways.
Sessions entering through teddy, clearly the fastest host, improved: mean
time to first token 13.0 → 9.6 s. Sessions entering through gb2, where gb1–gb4
score about the same, got much worse: mean 16.8 → 34.9 s, p90 36 → 87 s, and
the prompt cache hit rate fell from 90.5% to 72.7%. The random draw spread
each session's turns across near-equal hosts, so most turns started on a cold
KV cache. Host switches between consecutive turns of a session doubled.

- **Near-equal hosts form a band.** Only hosts whose predicted time to first
  token is within 1.25× of the best one are considered. A clearly faster host
  still wins outright.
- **This node first.** If this node is in the band, it serves the request
  locally.
- **Then the session's host.** A request carrying `X-Session-Affinity` or
  `X-Session-Id` goes to the band member chosen by a rendezvous hash of the
  session and the host name. Every entry node makes the same choice, so a
  session returns to the same host while it has a free slot. When that host is
  full the next one in the band takes the turn, and the session goes back once
  a slot frees up.
- **Otherwise the weighted draw, over the band only.** A slower host outside
  the band is no longer drawn at all. The 5% trickle to unscored hosts is
  unchanged.

## v2.7.0-beta2

**Performance routing now measures llama.cpp models that answer through
`reasoning_content`.** In beta1, a request without the `think` field (most
clients) never produced a sample on such a model: granite-4.2-8b on gb1 and
n100, for example. The fleet therefore showed no scores. Without `think`,
viiwork renames `reasoning_content` to `content`, and it writes the new key and
its value as separate pieces. The first-token check looked at each piece on its
own and never saw one. It now also checks where consecutive writes meet. The
extra check uses a small fixed buffer, so the per-token path still allocates
nothing, and the bytes the client receives are unchanged.

## v2.7.0-beta1

A pre-release, published so the fleet can measure performance routing before
v2.7.0. It also carries everything listed under v2.6.2, which was never
published on its own.

**Routing follows measured speed.** Hosts differ: an A4000 pair prefills about
three times faster than a Radeon VII pair. Until now the router only counted
free slots and always served on the entry node first.

- **Every host measures itself.** The node that runs a request records its
  time to first token, from the moment a local slot takes the request to the
  first streamed chunk that carries text or a tool call. The time is split
  into a fixed overhead and milliseconds per 1,000 uncached prompt tokens.
  Queueing and the network hop are left out, because free slots and RTT
  already cover them.
- **Scores are shared through the capacity report.** `/v1/capacity` carries
  three new fields: `ttft_overhead_ms`, `prefill_ms_per_1k` and
  `perf_samples`. All are additive and omitted when the node cannot say, so a
  node one version behind simply publishes no score.
- **The last ten minutes count, with a remembered baseline.** A score comes
  from one-minute buckets, ten at most. When fewer than five samples are
  recent, it leans on the host's last well-sampled value, which is saved in
  `state_dir/perf.json`. Changing a model's engine, weights, GPUs or args
  drops the saved value.
- **Every node picks by predicted speed.** Among hosts with a free slot, this
  node included, a node picks at random, weighted by 1/prediction³. The
  prediction is overhead + rate × prompt size + RTT. A host twice as fast gets
  about eight times the traffic, and slower hosts still get enough to stay
  measured.
- **New hosts earn their place.** A host that publishes no score is priced at
  the fleet median and gets a 5% share of traffic until it is measured.
- **Nothing changes until there is data.** With no scores anywhere, routing is
  exactly as before: the local backend first, then the member with the most
  free slots. Pins, forwards, refusal marks, `stale_after`, reservations and
  the queue all work as before.
- **`routing.performance`** (default `true`). Set it to `false` for the old
  routing. Measuring continues either way, and `/v1/status` still shows the
  scores.

**Engines are asked for token counts.** To know how many prompt tokens were
actually prefilled, the executing node adds `stream_options.include_usage` to
streamed requests for llama.cpp and vLLM. It removes the resulting usage chunk
again for a client that did not ask for it, so that client receives the same
bytes as before. vLLM backends now start with
`--enable-prompt-tokens-details`. FreeToken reports no cached-token count, so
FreeToken hosts are not scored. A side effect: `tokens_total` now also counts
streamed requests from clients that never asked for usage.

**Seeing it.** `/v1/status` shows each model's score under `perf`, `/mesh`
shows each host's prefill rate beside its slots, and `viiwork top` shows it in
the host line.

Before v2.7.0 this beta is measured on the fleet with performance routing off
and on. The measurement records mean and p90 time to first token and the cache
hit rate for each entry node.

## v2.6.2

**Faster rollouts.**

- **`viiwork update` stages every host at once**, at most eight together.
  Staging changes nothing a host runs, so there was no reason to download and
  verify one host at a time. Each host reports as it finishes, and any failure
  still activates nothing.
- **`--parallel N` activates in waves** of up to N hosts, waiting for the whole
  wave to confirm and rejoin the mesh before the next. The default, 1, is the
  old one-at-a-time rollout. The node the CLI talks to is still last and
  alone, and no wave takes down every live host of a model, counting hosts
  outside the rollout. The plan shows the waves before the phrase. A host that
  fails stops the rollout after its wave, with every host of that wave
  reported.

**`viiwork stop` and `viiwork start`.**

- **`viiwork stop` stops this machine's node and every model it runs** (sudo
  on Linux): the node leaves the mesh and drains first, and the command
  returns once its API has gone quiet. On a Mac it boots out the LaunchAgent,
  so KeepAlive does not start it again; on Linux it stops the engine helper,
  then the compose project. It stays stopped until `viiwork start` or the
  next boot or login. Like uninstall it goes by the install manifest, and on
  a host set up by hand it says so rather than guess.

**Releases come from GitHub and nowhere else.**

- **`update.source` accepts only `https://github.com/janit/viiwork/releases/download`.**
  A release was always verified against the compiled-in key, so another host
  could not smuggle code in, but a mirror could still choose which signed
  releases a node saw, withhold them, or watch the fleet ask. Any other value
  is now refused at start, and by the Docker engine helper; the key remains so
  existing files keep parsing.
- **A download follows a redirect only to GitHub's asset hosts**
  (`*.githubusercontent.com`, over https) or within the source's own host.
  Anything else is refused before the other host is asked.

**Releases through viiwork-parrot.**

- **A node takes the release archive from its host's viiwork-parrot**, with
  the other mesh members as peer hints, checked against the signed
  `SHA256SUMS` it fetched from GitHub. Parrot absent, refusing, stalled for
  2 minutes, or wrong: the node logs why and downloads the archive from
  GitHub. Parrot's copy of the signed files is used only while GitHub is
  unreachable, and a definite answer from GitHub (404, a bad signature) is
  final. viiwork-parrot does not serve releases yet, so every node downloads
  from GitHub until it does.

**Fixes from a six-lens review.**

- **Routing:** a refusal mark is cleared, and in-flight forwards are counted,
  from when a capacity report was requested, not received — a poll in flight
  across a refusal carries the peer's state from before it, and sent the retry
  straight back to the member that just refused.
- **Routing:** a forward for a model the receiver does not serve (dropped on
  reload, or a restart with another config) is a 503 refusal the origin retries
  elsewhere, not a 404 handed to the client.
- **Pipelines:** a step refused for capacity answers 429 with Retry-After, not
  502.
- **Discovery:** a node advertises the smallest context its healthy backends
  report, the one every backend the router may choose can honour.
- **/v1/cluster:** a member status older than four polls is dropped, so a
  member whose API is wedged shows no status instead of frozen numbers, and its
  cost stops counting toward the cluster's.
- **Power:** a GPU-sum reading counts only while every card that has reported
  still reports a wattage; a stale or powerless card is not 0 W.
- **Open mesh:** a write must come from a program on the machine — a request
  carrying `Origin`, or naming a non-loopback `Host`, is refused, so a web page
  in a local browser cannot change aliases or trigger an update.
- **`viiwork alias`** reads the mesh secret from a Mac install's LaunchAgent,
  as `viiwork update` does.
- **Updates:** the confirmer keeps polling through an unreadable
  `state.json`; a failed `sudo viiwork init` engine-helper add is not recorded,
  so it can be retried.
- **Performance:** the output capture grows by doubling (a full 2 MiB capture
  allocates 4.4 MB, not 10.8 MB); a failed catalogue upstream is not retried
  for 30 s.

## v2.6.1

**The engine follows the release, and the four issues v2.6.0 shipped as
known are fixed.**

**The engine follows the release.** In v2.6.0 a wizard install's
self-update moved the viiwork binary only.

- **Docker:** the wizard installs a host helper, `viiwork engine-sync`, run as
  root by the systemd units `viiwork-engine.path` and `viiwork-engine.timer`.
  It keeps the compose file's image on the release the node runs: it pulls
  and checks a release's image at stage time, swaps it in on activation, and
  swaps it back on a rollback. It verifies every release's signature itself
  and requires the image's viiwork to be byte-identical to the signed one.
  From the state directory, which the container can write, it takes only a
  version name. Once a release confirms, it also updates
  `/usr/local/bin/viiwork`, so the host's CLI moves with the fleet.
- **A machine installed by v2.6.0 or a beta has no helper.** Its updates move
  the binary only until `sudo ./viiwork init` from v2.6.1 adds it. On an
  existing install that is all init does: the config, the compose file and the
  running node are left alone.
- **The helper goes back only to an image this host has run.** A container
  that wrote an older signed version into `state.json` would otherwise pick
  the release its host runs, past `/v1/update`'s downgrade gate. Rollbacks are
  unaffected; `--allow-downgrade` to a version the host never ran is refused
  there. The helper removes the images it pulled once nothing needs them, and
  activation waits until the release's image is pulled and verified.
- **Mac:** the llama.cpp build is pinned in the signed binary with its
  sha256. Staging fetches the release's build beside the running one, and a
  model running the wizard's llama-server always runs the build of its own
  viiwork's pin, so a rollback takes the engine back too.

**Also fixed:**

- **`viiwork update rollback` works after a host confirms.** It goes to the
  release that was last good before, remembered in `releases/previous`, not
  in `state.json`, so a beta4 or v2.6.0 launcher still reads the state.
  `viiwork update status` shows it.
- **`viiwork top` and `/mesh` drop an in-flight row when its node restarted**
  under the same name. `/mesh` used to keep such a row until the page
  reconnected, even when the member was gone for good.
- **The pinned llama.cpp download makes no GitHub API call,** so it cannot hit
  the API's rate limit. A lookup for any other tag sends `GITHUB_TOKEN` when
  it is set.

**Known:** `viiwork uninstall` on a Mac leaves llama.cpp builds that updates
fetched later under the llama root.

## v2.6.0

**Set up a machine with one command, add the next with one code, update the
fleet with one more.** Everything from v2.6.0-beta1 to beta4 below, tested on
real hardware, plus a documentation pass and an adversarial review of every
new feature.

- `viiwork init`: the first-run wizard. Linux (NVIDIA, in Docker) and Apple
  Silicon (native, under a LaunchAgent). `viiwork join-code`, and
  `viiwork uninstall`.
- Signed, reproducible releases; nodes that update themselves; `viiwork update`
  rolling a release across the mesh one host at a time.
- `viiwork top`, and macOS as a first-class node.

**Tested on real hardware:**

- `init`:
  - an NVIDIA host (three A4000 cards reached through CDI), beta3;
  - an M3 Max MacBook with App Store Tailscale and viiwork-parrot models,
    beta4.
- `join-code` from a second new machine.
- `uninstall` on both.
- A beta3 → beta4 self-update, and a fleet of seven machines taken to beta4
  with rolling updates enabled.

### Since beta4

**Documentation, reviewed as a newcomer would read it.**

- The README's Quick Start and `docs/setup.md`:
  - download, check and run for Linux and the Mac, prerequisites first;
  - what to do when the wizard writes the config only (AMD);
  - the logs on both platforms;
  - a new "Updating" section.
- `docs/releases.md` shows how to verify a signature from a download.
- `docs/configuration.md` no longer says there is no interactive setup.
- `viiwork update` on a Mac reads the mesh secret from the node's LaunchAgent,
  as `join-code` does.
- The usage line lists what each command takes.
- On a Mac, the wizard says how to put `~/.local/bin` on `PATH`.

**Found by an adversarial review, fixed:**

- **`state.json` is read leniently.** The launcher is the oldest binary, and it
  must read what a newer release wrote, or a rolled-back node could not start.
- **A host still loading a model is not activated.** Its baseline would have
  left that model out, so a release that could not load it would have
  confirmed.
- **A rollout waits for each host to be back in the mesh before the next.** A
  release that broke membership would otherwise confirm host after host.
- **llama-server gets `--log-verbosity 1` only when its `--help` lists the
  levels.** An older build reads the number as a threshold that also turns on
  debug, request bodies included, so it keeps `--log-disable`, and prompts
  never reach the log.
- **The wizard's model scan:**
  - it follows a symlinked models directory;
  - it maps an absolute link to the file it names inside the container's
    mount;
  - it skips anything that is not a regular file (a FIFO would hang it);
  - it cleans text from GGUF headers and file names before printing it.
- **A Mac setup that stops before starting removes its LaunchAgent,** so nothing
  starts half-installed at the next login.
- **SIGHUP is caught before startup.** Its default action ends the process, and
  systemd's `Restart=on-failure` counts that as a clean stop.
- A private build of a pre-release (`v2.6.0-beta4-g<sha>`) compares as that
  pre-release.
- The confirmation phrase is `YES I WANT TO UPDATE THE NODES ABOVE`: it is
  true for a partial rollout too.
- Smaller:
  - `viiwork top` cleans a node's version in its failure line;
  - the open-mesh and missing-secret messages say what actually works;
  - the example compose file uses `restart: always` and mounts `/etc/viiwork`
    as a directory.

**Known, for v2.6.1 or later:**

- After a host confirms a release, `viiwork update rollback` has nothing to
  roll back to. Going back is a manual binary or image change.
- A self-update moves the viiwork binary only. A wizard install's engine (the
  Docker image, or the Mac's llama.cpp) stays as installed until a reinstall.
- `viiwork top` can keep an in-flight row after a member crashes and comes
  back under the same name.
- `llama.cpp` release lookups use GitHub's API without a token, so behind a
  shared address they can hit its rate limit.

## v2.6.0-beta4

### What the first Mac install found

beta3's `viiwork init` installed a MacBook (M3 Max, App Store Tailscale,
models from viiwork-parrot). It joined the fleet with a code, from a host
other than the first, and served granite. It reused the llama.cpp build
already on the Mac and left it unclaimed, as designed. It needed one manual
fix on the way, and these came out of it:

- **A Mac node finds its tailnet under launchd.** The App Store Tailscale
  binary acts as its CLI only when `TERM` is set. A LaunchAgent has no
  `TERM`, so the binary tried to start its GUI and printed "The Tailscale GUI
  failed to start" instead of the JSON status. The node then waited for its
  tailnet address, and launchd restarted it every few minutes. The node now
  runs that CLI with `TERM=dumb` when its own environment has none. A
  hand-built Mac node worked only because a shell wrapper on its `PATH`
  happened to supply the missing piece.
- **A status that is not JSON is quoted in the log.** "invalid character 'T'"
  alone hid the message above.
- **The wizard's wait notices a restart loop.** A node that keeps exiting
  answers its API after every start, so the wait held for its whole budget.
  Uptime going backwards between polls now ends the wait with the reason.
- **The models-directory prompt:**
  - it suggests viiwork-parrot's `data_dir` when parrot is set up;
  - an empty answer asks for the directory, instead of reporting a malformed
    path;
  - `~` means the home directory.

## v2.6.0-beta3

### What the first real install found

beta2's `viiwork init` installed a host with three RTX A4000 cards and
Docker reaching them through CDI. It joined the fleet with a join code and
served TranslateGemma, but only after three fixes, all found on the way:

- **A backend that cannot load now says why.** The llamacpp engine started
  llama-server with `--log-disable`, which silenced its errors too, so a model
  whose chat template llama.cpp could not parse died as `dead` with no reason
  anywhere. Backends now run with `--log-verbosity 1`: errors reach the node's
  log, and the per-request info lines stay out.
- **Config edits reach the node.** The generated compose file mounted
  `viiwork.yaml` as a single file. That pins the inode, so an edit saved as a
  new file (`sed -i`, many editors) stayed invisible, and a SIGHUP reloaded
  the old config. The wizard now mounts `/etc/viiwork` as a directory, and so
  does `configs/docker-compose.v2.example.yaml`. Existing hand-built hosts
  keep the old mount until their compose file is edited.
- **Models that need llama.cpp flags are documented.** A chat template that
  llama.cpp's Jinja handling rejects needs `args` such as
  `["--no-jinja", "--chat-template", "gemma"]`. The wizard cannot see this in
  a model's header, so `docs/setup.md` says what the log shows and what to
  add.
- The manifest records the compose project's volumes as `[]`, not `null`.

## v2.6.0-beta2

### Found on the first real host

- **The wizard accepts NVIDIA cards reached through CDI.** On an Ubuntu
  26.04 host with the NVIDIA Container Toolkit installed, Docker had no
  `nvidia` runtime registered. So `driver: nvidia` failed, while CDI devices
  (`nvidia.com/gpu=all`) worked. beta1 refused such a host.
  - The wizard now checks the devices Docker has discovered, and writes a CDI
    compose file when the cards are there.
  - It falls back to the registered runtime otherwise.
  - Its refusal message now names both fixes.
- **A beta is a GitHub pre-release.** The release workflow creates a tag with
  a pre-release suffix as a pre-release, so `releases/latest` stays on the
  last full release.
- **The README's Quick Start runs the setup wizard.** Setting a machine up by
  hand is a subsection below it.

### From an audit round

- **Member clients never follow a redirect.** No member endpoint redirects,
  and a member answering 3xx must not steer this node's request to another
  address, so the 3xx comes back as the response.
- **A client gone during a non-streaming write is recorded as aborted**, not
  as a completed request.
- **A failed restore of an earlier update stage is reported**, instead of
  being silently dropped.
- **Pipelines:**
  - a step failure names its model;
  - the source text is read from content given as parts too;
  - a recursive step is refused as a start error, rather than by
    `log.Fatalf`.

## v2.6.0-beta1

### Download it, run it, answer a few questions

**`viiwork init` sets up a machine.** Run `sudo ./viiwork init` on Linux, or
`./viiwork init` on a Mac. `./viiwork` on a terminal with no config starts it
too. The wizard finds the GPUs, then scans a models directory and lists each
GGUF with its architecture and size. It proposes a layout, which you can
accept, edit or trim, and asks about the mesh. Before writing anything it shows
every file with its content, the secret masked, and on a yes it writes them,
starts the node, and runs the `viiwork-accept` config, ready and join checks.
`docs/setup.md` is the guide.

- **Nothing is written before the last yes.** Ctrl-C or end of input at any
  question leaves the host untouched. The config goes through the node's own
  `config.Parse` and `Validate` first, so a layout the node would refuse is
  shown with the reason and asked again.
- **The layout comes from the model files' headers.**
  - Weights come from the file size; the KV cache from the attention layers
    only, since hybrid models such as Qwen3.8 keep a cache in one layer in
    four.
  - Discrete cards are grouped by the smallest card times the group size,
    because llama.cpp splits evenly.
  - A Mac plans against its Metal budget, shared by every model.
  - A model that does not fit is shown with what it needs.
- **Linux runs the node in Docker** from a published engine image (NVIDIA
  today), with `restart: always`, the state directory as a host path, and a
  90 s stop grace. Other GPUs get the config and no start, with the reason:
  gfx906 has no published image, and the Vulkan build cannot pin a backend to
  its cards. A development build is config-only too.
- **A Mac runs natively** under a user LaunchAgent, with no sudo. llama.cpp is
  fetched at the binary's pin and checked against the sha256 GitHub publishes
  for the asset. The archive is unpacked through `os.Root`, so no entry can
  land outside the build directory. A build already fetched by hand is reused
  and left alone.
- **Preflight refuses rather than overwrites.** It refuses when:
  - a config, `mesh.env`, compose file or install manifest already exists;
  - a container named `viiwork`, or a loaded agent, shows a node set up by
    hand;
  - Docker, Compose v2 or the NVIDIA Container Toolkit is missing;
  - a port is busy;
  - a Mac has no GUI session.
- **A node that does not come up keeps its files.** The wizard prints each
  unhealthy backend's status and phase and the last log lines, then how to
  retry and how to undo. A large model's load is waited for model by model,
  since `/health` stays 503 until one loads. A backend that dies ends the wait
  at once.

**Join codes.** `viiwork join-code` prints one pasteable string that carries
the mesh secret and a seed address (`viiwork1-…`, with a checksum). The next
machine's wizard takes it at the mesh question. The code *is* the secret and
says so. On a Mac, join-code reads the secret from the agent's plist.

**`viiwork uninstall` removes exactly what the install created.**
- It trusts the install manifest (`install.json`) only within the paths an
  install uses. Entries elsewhere, other projects' images, and paths that run
  through a symlinked directory are skipped and named.
- It stops the node the normal way first, and a failed stop removes nothing.
- Nothing is ever pruned.
- Model weights are kept unless `--delete-models`, which lists them and asks
  separately.
- A host set up by hand has no manifest, so uninstall refuses;
  `--from-config` only lists what its config points at.

### Signed releases and rolling updates

- **Releases are reproducible archives with a signed `SHA256SUMS`.**
  - CI builds them.
  - The publisher rebuilds, compares and signs locally with ed25519
    (`scripts/release-sign.sh`, `viiwork-release`). The signature covers the
    version too.
  - The public keys are compiled into every build. `docs/releases.md`.
- **A node can update itself.** Enable it with `update.enabled: true`, default
  off.
  - `/v1/update` stages a release: it verifies the signature and checksum,
    checks the binary runs and reports its version, and checks this host's
    engines meet the release's minimum versions.
  - It then activates and confirms against the backends that were healthy
    before. A dead backend, or a missed deadline, rolls back.
  - Writes are authorised like alias writes.
- **`viiwork update` rolls a release across the mesh.** It asks for a typed
  phrase, stages everywhere first, then activates one host at a time with the
  entry node last, and stops at the first rollback. `status` and `rollback`
  act on one node.
- **Engine images** (`viiwork-llamacpp-cuda`, `-vulkan`, `viiwork-vllm`) are
  upstream engine images with the verified `viiwork` added as one layer.
  Their base is pinned by digest in `docker/pins.env`, and each tag is written
  once.

### `viiwork top`

A live full-screen view of the whole mesh from any terminal:
- hosts, model totals and in-flight requests;
- per-host GPU history graphs and backends.

It is read only, built on `golang.org/x/term`, which is the fourth dependency.
`--once` prints one frame, and `--host` opens a host. Everything drawn from the
network is sanitised.

### macOS (Apple Silicon) as a node

A Mac runs llama.cpp on Metal as a normal mesh member:
- `gpu.vendor: apple` lets several models share its one GPU;
- GPU telemetry comes from `ioreg`, and host RAM on darwin;
- tailnet status works with any Tailscale build;
- LAN mode uses the darwin default route.

`docs/macos.md`. The default `--config` on a Mac is
`~/.config/viiwork/viiwork.yaml`.

### Smaller

- `/chat` shows live tokens per second.
- `internal/durable` writes each file through a temporary file of its own, so
  concurrent writers never tear the target.
- The llama.cpp version is read from `llama-server`'s current version line.

Additive only: the `update:` config block and the `/v1/update` wire types are
new, and no existing key or field changed.

At the time of beta1 none of this had run on real hardware; beta2 to beta4
below are what that found.

## v2.5.0

### A six-lens review, and everything it found

A review of the whole tree through six lenses — security, error handling, type
safety, performance, architecture and simplicity — and the fixes for all of it.

**Security: the browser boundary now holds.**

- **The engine's CORS header no longer leaks through.** llama-server echoes any
  `Origin` into `Access-Control-Allow-Origin`, and the proxy copied it back, so
  a refused origin could read inference output. `Origin` is no longer sent to
  engines or peers, and every `Access-Control-*` header from them is dropped:
  the node's CORS layer is the only authority.
- **Cross-site writes are refused before routing.** A state-changing request
  whose `Origin` is neither the node's own page nor allowlisted gets 403 — on
  every endpoint, inference included. Power and alias writes must be
  `application/json` (415 otherwise), so no browser can send one as a simple
  request; a bodiless untyped write is still accepted, so an older alias CLI
  keeps working. Before this, any page could power a host off.
- **The CORS default is this tailnet, not every tailnet.** `*.ts.net` admitted
  anyone's Funnel pages; with `allow_origins` unset the node now derives
  `*.<tailnet>.ts.net` from tailscaled, falling back to local origins.
- **Secrets stay out of logs and argv.** The ENTSO-E key is redacted from fetch
  errors, and the BMC password goes to `ipmitool` through `IPMI_PASSWORD`.
- A node bound to every interface (`api.host: 0.0.0.0`, the default) says so
  at startup.

**Failures are no longer reported as success or as measurements.**

- **A stream cut off mid-response is aborted**, not closed as a complete 200;
  the request is recorded as aborted and its slot is always released, panics
  included.
- **A capacity refusal is a 503 with `Retry-After`**, not a 502.
- **Stale power readings go absent.** A BMC or `rocm-smi` that stops answering
  no longer freezes its last wattage into the energy rings, the cost tracker or
  `/v1/status`; the cost tracker no longer bills an outage at the rate that
  ends it.
- **`energy_kwh_30d` is read from the hour tier.** The day tier caps covered
  seconds at 65 535, so full days read about 24% low. Day roll-ups follow local
  midnight across DST, and a torn or failed `models.txt` append no longer
  shifts model indices.
- Alias push/pull applies the same validation as broadcasts (a live entry
  needs a target, versions are bounded), and the meshauth skew check no longer
  overflows.

**Performance.**

- The activity ring is a real circular buffer: an emit no longer copies the
  whole ring (386 KB per event at the default size, now 264 B).
- `/mesh` fan-out is one hub per node — one follower per member and one
  snapshot loop — instead of per viewer, so dashboards no longer evict each
  other's followers at a member's subscriber cap. Follower backoff resets after
  a healthy stream.
- Untagged `reasoning_content` is renamed on the bytes (about 52 → 6 allocs
  per token); aliased requests splice the model name instead of re-encoding the
  body; captured output stops decoding past the history cap; the origin queue
  no longer re-picks every waiter on each wake; energy reads touch only the
  slots in range; `/mesh` updates prompt rows in place.

**Architecture and simplicity.**

- The route table sends every path in the C8 dialect registry to inference,
  and engine blank imports live in one place, `internal/engine/all`.
- Pipelines dial the address the API actually bound, not `127.0.0.1`.
- The fleet capacity types are frozen in `meshapi/wire_test.go`.
- The status and capacity pollers share one core, member traffic uses one
  client constructor (`mesh/meshclient`), JSON responses go through
  `internal/httpjson`, and `internal/alias` no longer imports the proxy.
- The v1 configs, compose files and scripts moved to
  `configs/private/v1-archive/` and are no longer published; `docs/models.md`
  gives its recommended layouts as v2 `models:` entries.

## v2.4.0

### Models from viiwork-parrot

**A model can name a viiwork-parrot catalog id instead of a file, and the host
keeps one copy of it.** `models[].source: viiwork-parrot:<id>` asks the host's
viiwork-parrot node (`viiwork_parrot.api`, default `127.0.0.1:7950`) for the
model's path at start; viiwork-parrot downloads it if needed, verifies every
sha256, seeds it and hands back the path. viiwork never downloads and keeps no
copy of its own. `docs/models.md` is the guide.

- **The fetch runs before the model's backends join the load gate.** A
  download of any length holds up no other model's load and never counts
  against `startup_timeout`; the backends show `starting` with phase
  `fetching`, and the node logs progress every 10%.
- **Start order doesn't matter.** If viiwork-parrot isn't running yet, the node
  waits for it, retrying up to once a minute.
- **A refusal is terminal.** An unknown id, a model not available on this
  host, a failed verification or no disk space marks the model's backends dead
  with viiwork-parrot's own message.
- **Paths must match.** viiwork-parrot answers with host paths, so a
  containerised node mounts its data directory at the same path; the node
  checks the path exists and says so if it does not.
- **llamacpp refuses a directory.** A folder model (a safetensors directory)
  needs an engine that takes one — vllm or freetoken.
- **`viiwork-accept config` checks a sourced model read-only**, through
  viiwork-parrot's `GET /status`.

Additive config keys only (`models[].source`, `viiwork_parrot.api`); no change
to the mesh contract.

## v2.3.1

### A dashboard loads the present, not the backlog

**Opening `/mesh` now replays the last 30 seconds of activity, not every
member's whole event ring.** Each activity stream replayed its node's ring when
it opened, and `/mesh` follows one per member, so a page load on a 12-member
fleet waded through thousands of events before it showed the present.

- **Replay is bounded by time** (`activity.ReplayWindow`, 30 s): every event
  from the window, plus — from before it — the events of any request still in
  flight. The dashboards rebuild their in-flight rows from replayed starts, so
  an inference running for minutes stays on a reloaded page instead of
  vanishing while it is still running.
- **Prompt history on `/mesh` starts short after a load.** It is filled from
  the stream, so it now opens with the last 30 seconds and grows from there.
  Older history is still on each node, via `/v1/activity`.
- The effect is per node: a member one version behind still replays its whole
  ring to whoever follows it.

## v2.3.0

### The fleet describes itself

**Point a coding client at any node and it discovers the models, the context
window it can actually rely on, and the capabilities — with no model list
written into a client config and no numbers typed in by hand.** Nothing to
regenerate when the fleet changes, because the fleet is the source.

The market standardised the transport and never standardised discovery.
OpenAI's `/v1/models` returns `{id, object, created, owned_by}` and has never
been extended, so every client either ships a hardcoded table of the models it
has heard of or makes the user type the numbers in. viiwork is unusually well
placed to answer: every format trying to close that gap assumes one host with
one model loaded, while a node already computes the minimum context across the
hosts its router would route to. That figure — the **served context** — is what
a client can safely size a prompt against, and it is what all three surfaces
below publish. `docs/autodiscovery.md` is the guide.

- **`/v1/models` now carries the window**, in both spellings the ecosystem
  converged on: `max_model_len` (vLLM's) and `context_length` (OpenRouter's).
  Both formats define their field as a prompt+completion total, which is what
  makes one figure correct as both; LiteLLM's prompt-only `max_input_tokens` is
  a different quantity and is deliberately not here. Widest reach for the least
  code, and a deliberate C4 change in its permitted form — additive, `omitempty`,
  so a node one version behind says "cannot say" rather than zero.
- **`/api.json` is the OpenCode model catalogue.** OpenCode has no `/v1/models`
  discovery for openai-compatible providers — an open feature request, not a
  feature — and no vLLM provider either, so a config naming one does nothing.
  What it has is `OPENCODE_MODELS_URL`, from which it fetches `<url>/api.json`.
  The client config is `"provider": { "viiwork": {} }` and one environment
  variable.
- **`/v1/model/info` is LiteLLM's shape, and it is what makes Roo Code work
  with no configuration at all** — the same client that otherwise makes you
  hand-type every number. Serving the document does not make a node a LiteLLM
  proxy: inference stays on the OpenAI-compatible endpoints, which is the
  transport these clients speak anyway. A node must never advertise a dialect
  it will not then accept requests in.
- **One canonical record behind all three.** `internal/discovery` holds what
  viiwork actually knows and every format is a thin serializer over it. Three
  formats each assembling their own view would be three things to keep true,
  and the first one written would quietly become the source of truth for the
  rest. A node test asserts all three name the same models and report the same
  number, because no single client would ever notice if they drifted.

**What viiwork will not claim.** There is no output ceiling distinct from the
shared window — a slot's context is one prompt+completion budget and the split
is the client's to choose — so `/v1/models` and `/v1/model/info` emit none, and
the models.dev document's required `limit.output` is documented in the code as
the client-side budgeting hint it is rather than as a capability. No cost, no
modality beyond text, and no architectural maximum, which no node knows.
`max_input_tokens` is the one knowing approximation, and it is a decision: it
is a slightly generous true bound, and the alternative is not "no claim" but
the 200000 Roo Code invents when the field is absent.

**The claim NOT to make**: universal zero-config for every client. Cline, and
Roo Code configured as a generic openai-compatible provider, still require
manual entry and will not read the enriched fields. OpenCode's own five-minute
catalogue cache also means discovery is up to five minutes stale during churn,
whatever viiwork does.

### The context floor is a promise again

**`/v1/fleet/capacity`'s `ctx` is now the minimum across fresh hosts that have
slots**, where it used to be the minimum across any fresh host. A draining or
slot-less backend could depress the window every client sizes its prompts
against while contributing no capacity the router would ever use — and it is
the smallest windows that drain first, so the wrong number was the likely one.
When no host has a slot the figure is now absent rather than borrowed from a
host that cannot serve it. This changes published numbers, so it is a
deliberate refinement with its own tests.

- **`api.catalog.upstream` chains a hosted catalogue back in.** Setting
  `OPENCODE_MODELS_URL` replaces the client's whole catalogue, so on its own it
  costs the user Anthropic, OpenAI and the rest; with an upstream configured the
  node serves both, its own entry winning on a collision. Off by default, fetched
  once per `upstream_ttl` (which must be positive, or every request would
  refetch), and an enrichment rather than a dependency — an unreachable
  upstream is logged and the fleet is served alone. A node on a tailnet does not
  acquire a route off it because a config file said nothing.
- **`api.catalog.provider_name` decides where the fleet sits in the picker.**
  OpenCode sorts providers by name, byte by byte, so the default is `" viiwork"`
  with a leading space — that is the whole mechanism, and a plain `viiwork`
  sorts below every capitalised hosted provider.
- **`api` is the node the client reached**, not a name baked in at build time:
  any node is an entry point and every node serves the whole mesh.
- `scripts/setup-opencode.sh` writes the two-line config against a node that
  serves a catalogue, and falls back to enumerating `/v1/models` once against
  one that does not.

### FreeToken 0.1.3

**The `freetoken` engine now generates FreeToken 0.1.3's command line, and
0.1.3 is the floor.** Upstream renamed `--moe-backend` to `--moe-strategy` and
left the old spelling as a deprecated alias that warns on every start; viiwork
generates the new one, which an engine below 0.1.3 rejects outright — the
backend dies at load with an argparse error rather than degrading. The pypi
channel of `docker/Dockerfile.freetoken` defaults to `0.1.3` instead of to
"whatever PyPI has today", so a rebuild reproduces the inference stack.

- **`models[].freetoken.moe_backend` keeps its name.** C1 freezes the YAML an
  operator writes; only the generated flag moved, and a second key spelled
  `moe_strategy` would buy nothing but a rule about which one wins.
- **Card selection stays the node's**, through `CUDA_DEVICE_ORDER` and
  `CUDA_VISIBLE_DEVICES`. 0.1.3 added `ft serve --gpu`, taking an `nvidia-smi`
  index or a UUID, and that is an argument for generating nothing rather than
  against: an index resolves against whatever ordering the process was handed,
  and the node has already narrowed the child to one card. The design decision
  to leave card selection to the node now rests on that instead of on the
  flag's absence.
- **`kv_reserve_tokens` is settled.** The clean-room spike had left it
  unverified. `--kv-reserve-tokens` is real and documented, the engine enables
  the expert cache it guards on its own for any offload-family strategy, and
  `kv_reserve_tokens: 0` does not mean "no reserve" — the flag is simply not
  generated and the engine keeps its own floor of 8192 tokens. The comment
  that called the flag unverifiable, and the example config, both said
  otherwise.
- **`/v1/stats` reports the bound card from 0.1.3 on**, so `BoundGPU` gets a
  real UUID rather than the "unknown" every 0.1.2 backend returned. The
  graceful-unknown branch stays: the engine still sends an empty list when it
  has nothing to say, and unknown is not a mismatch.
- **Nothing of 0.1.3's new surface is generated.** Image input
  (`--text-model-only`, `--image-max-tokens`, `--allowed-media-domains`) and
  the rebuilt quantization path (`--quant-backend layer[.kind]=name`, which
  retires `--nvfp4-backend`) are model properties, and model properties belong
  in `models[].args`. The engine package generates what the *node* decides.

**Upgrading a FreeToken host is not only a version bump.** Multimodal
checkpoints build their vision tower by default now, so an FTW converted before
its family served images carries no encoder and `ft serve` refuses it — a
backend that loaded yesterday walks down the health ladder to `dead` today.
`--text-model-only` in `models[].args` is the quick answer; NVFP4 dense exports
and Qwen3.8-Flash-Next may need a real repair (`ft checkpoint`, or upstream's
`scripts/ftw_hotfix.py`). `BUILDS.md` has the list.

### The README is a front door again

The README had grown to 949 lines and still opened
with a v2.0 migration notice and a Radeon-VII-only premise that the code had
outgrown — three engines now, ROCm *and* CUDA. It is 325 lines, and the detail it
used to carry lives in seven new references that are actually linked.

A visitor now meets the screenshot and what viiwork is; an operator follows one
hyperlink to the depth they came for. Outbound documentation links went from
**2 to 26**, and every one is checked.

#### The fan-out

| New document | What moved into it |
|---|---|
| `docs/configuration.md` | Every config key: models, tensor-split, reloading, pipelines, GPU power limits, environment variables, host requirements |
| `docs/mesh.md` | Discovery, secured and open mode, routing and refusal handling, aliases |
| `docs/dashboards.md` | `/`, `/mesh`, `/chat`, `/prompt`; how the live view is reconstructed; prompt and output history |
| `docs/power-and-energy.md` | Fleet power, ENTSO-E cost tracking, the durable energy store, IPMI chassis control |
| `docs/models.md` | The measured catalogue, the gfx906 tuning rules, and **large models on one card via FreeToken's MoE offload** |
| `docs/security.md` | The trust model, what the lack of authentication exposes, CORS |
| `docs/operations.md` | Scripts, `viiwork-accept` acceptance checks, the MCP server |

Content moved largely verbatim; this is a relocation, not a rewrite. Seven
existing documents that the README had never linked — `api-integration`,
`consuming-fleet-capacity`, `thinking-models`, `energy-store-format`,
`tensor-split-design` among them — are now reachable from a Documentation index.

#### FreeToken's large-model story is written down

The README stated the "must fit in one card or pay a ~3× tax" rule as universal.
It is not: that is a property of dense models on llama.cpp, and the `freetoken`
lane breaks it deliberately. FreeToken runs **one card per process** and reaches
models larger than the card by keeping only a sparse MoE's hot experts resident
and streaming the rest from host memory — which is how the fleet serves
DeepSeek-V4-Flash on RTX 5090s.

Three things an operator needs before planning one, now documented: the slow load
**is** the offload working (hence the 30-minute default `startup_timeout` against
llama.cpp's 10); `kv_reserve_tokens` must be set to at least `context`, because
the engine enables its expert cache on its own and `0` leaves an 8192-token
floor; and **the advertised context is not the servable
context** — a live capture shows 1,048,576 advertised against a 64,128 KV pool, a
factor of 16, which viiwork does not correct.

#### Fixes carried in the move

- `BUILDS.md` absorbs the README's duplicate "Docker Build" section, and gains
  the missing reason the gfx906 FP8 patch exists
- Host requirements covered AMD only; CUDA and CDI are now there
- Cost tracking said "Nord Pool" and then configured ENTSO-E
- The `setup-node.sh` removal was explained twice, at length
- Scripts gained `deploy.sh`, `version.sh`, `verify-environment.sh`,
  `download-*.sh` and `fetch-engine.py`
- Prose cross-references ("see *Energy History*") are anchors that click


## v2.2.0

**Three engines, and the fleet now runs all three at once.** llama.cpp on
gb0-gb4, vLLM on plexie, FreeToken on grizzly and yeti — one binary per machine,
one mesh, one OpenAI-compatible API, and a request goes to a free slot wherever
one exists no matter which engine answers. The entries below under
`v2.2.0-beta1`, `-beta2` and `-beta3` are kept because they say why each part is
the way it is.

**beta1 said this becomes v2.2.0 when a real model runs on the hardware it is
meant for.** It has. FreeToken serves DeepSeek-V4-Flash on RTX 5090s — the
Blackwell path beta1 listed as untouched — and a 60-minute fleet soak put 104
slots across 7 models and all three engines through 0.1x to 4x of capacity.

### What the soak found

Fleet-wide on beta3: 10 nodes, 7 models, 104 slots, six phases from warm to 4x
and back to half.

- **Backpressure is well formed.** 15,591 over-capacity requests — 5,115 served,
  10,471 refused, every refusal a 429 carrying `Retry-After`. No 503s, because
  the models were always *served*, just full; zero dropped connections and zero
  timeouts under load.
- **Admission control protects throughput.** Served counts were effectively
  identical at 2x and 4x, so doubling the offered load changed only how much was
  shed. `busy` stayed pinned at 104/104 throughout — a fleet in congestion
  collapse would show it falling.
- **Queue depth is predictable.** It tracked in-flight minus slots to within two
  requests: 106 observed against 104 predicted at 2x, 313 against 312 at 4x.
- **Recovery is complete.** 314 queued back to 0, TTFB to 1.08x of the baseline,
  nothing stranded — so the refusal mark, where a refused forward marks that
  (member, model) full until a report received *after* the refusal, holds at
  fleet scale.
- **A quarter of the traffic was addressed by alias** rather than by real name,
  exercising beta3's per-request resolution on the origin node, with zero
  transport failures.
- **One finding, and its shape is warm-up rather than overload.** Five requests
  exceeded a 180 s client timeout, all on `Ornith-1.5-35B-A3B`, all early and
  all under light load; a 35B MoE at 262144 context on gfx906 pages in slowly,
  and the model got faster as the run went on. Nothing after t+767 s, including
  under 4x. Worth knowing before anyone sets a shorter client timeout.

### Since beta3

- **The mesh dashboard stopped painting under load; it now paints on a clock.**
  `/v1/mesh/stream` replays the local event ring and every member's, so opening
  `/mesh` against a fleet under soak delivered some 15,700 events back to back —
  and the page rendered once per event, each one rebuilding the thousand-row
  prompt list, the activity feed and the in-flight list from scratch. Measured
  in a browser against the live fleet: **2 frames in 30 seconds**, single tasks
  blocking the main thread for **57 s**, and the page so far behind its own
  stream that it showed 78 in-flight rows against the 2 actually running.

  Repaints are coalesced onto the 200 ms tick that already existed for in-flight
  ages, so a burst paints once with every event of it folded in. Same
  measurement after: **1,705 frames**, worst gap **0.5 s**, **1.3 s** blocking,
  and the in-flight list correct. Nothing is dropped — events fold into the same
  maps under the same caps, and only repaints that would have drawn the same
  rows are merged. `web/pages_test.go` fails if a renderer is ever called from a
  per-event handler again.

  A viewer's browser was the whole of it: nodes, routing and the API never saw
  this.

### Not in this release

- `scripts/deploy.sh` still drives v1.x layouts and has not been converted.

## v2.2.0-beta3

**`/v1/fleet/capacity?model=` resolves aliases.** beta2 matched the query as an
exact string, and capacity reports carry real model names only — aliases are a
router concept, resolved on the inference path and never reaching this one. So
`?model=stable-translate` returned an empty `models[]` for a live alias every
node serves.

Not cosmetic. An empty `models[]` is the documented signal for "the fleet
cannot serve this", and it sits in the fallback table in
`docs/consuming-fleet-capacity.md`. A consumer whose model is an alias — which
is the configuration we recommend, because it is the whole point of aliases —
fell back to its hardcoded constant forever, silently, with no error anywhere:
the pre-endpoint behaviour, while believing it was fleet-sized. Found against a
live beta2 fleet while wiring up the first consumer.

The filter now asks the resolver the handler already holds. Resolve is identity
for a real, unknown or shadowed name, so the inference path's rules hold here
unchanged — a real model of the same name still wins.

**An alias nothing serves is `200` with an empty list, not `503`.** On the
inference path the 503 is right: the caller asked for work to be done and it
cannot be. A capacity query is a different question, and this endpoint has
already answered it — zero capacity is exactly what the empty list says. A 503
would read to a consumer as "the platform is down" and trip the same branch as
an unreachable node, over a normal operating state.

**New: `resolved_from`.** The response reports the real model in `name` and
echoes the alias that was asked for in `resolved_from`, present only when
resolution actually rewrote the query. The alias never goes in `name` — that
would make two nodes disagree about a model's name depending on how it was
asked for. Inference already reports the real model for an aliased request, so
this is one rule rather than two.

Additive to C4. Against a beta2 node an alias lands in the existing "model
absent from `models[]`" fallback row rather than erroring — degraded, not
broken, but silent, so log which branch was taken.

## v2.2.0-beta2

**`/v1/fleet/capacity`** — one node's view of what the whole mesh can serve,
per model, with a per-host breakdown. Added after beta1 rather than folded into
it silently: beta1 is on the fleet being tested, and what is under test should
be what ships.

It exists because a consumer sizing its own concurrency had no way to see the
fleet. `/v1/capacity` is node-local, so gb1 answers 12 for a model the fleet
serves 36 of. routemap4 was configured at 4 — and because viiwork fills a
node's own slots before forwarding, four in flight never crossed gb1's 12, so
gb2 and gb3 were never reached at all. 24 slots idle by construction.

Aggregated from capacity reports every node already holds, so it adds no
inter-node traffic, and `/v1/capacity` is untouched. Totals count only reports
`capacity.Fresh()` accepts — the router's own predicate, so what a consumer is
told matches what the router will use. A host the node has lost sight of is
listed with `stale: true` and **no numbers**: absent is not zero, so "the fleet
shrank" stays distinguishable from "we cannot see gb3". `view` names the
answering node, and `ctx` is the minimum across fresh hosts.

`docs/consuming-fleet-capacity.md` is the integration guide: poll on a
5-minute cache, keep the configured capacity as the floor for every failure
case (**including the 404 an older node returns**), spread ingress across
`hosts[].api`, and let the existing queue absorb the overshoot as latency
rather than errors.

Additive to C4. A beta1 node and a beta2 node interoperate; the older one
simply does not serve the path.

## v2.2.0-beta1

**A beta, and the reason is the scale of what has been served.** Both engines
have now run for real: on teddy, one node served `vllm serve` and `ft serve`
backends side by side, each on its own A4000, both reaching healthy and
answering requests, with the node joined to the fleet's secured mesh and both
models visible from gb1. What has NOT happened is a production checkpoint — the
smoke test ran Qwen2.5-0.5B, and A4000 is Ampere, so NVFP4 and FreeToken's
arch-specific kernel cache remain unexercised. This becomes v2.2.0 when a real
model runs on the hardware it is meant for.

**The vLLM and FreeToken engines ship in the binary.** viiwork now serves three
engines from one process: llama.cpp on ROCm, vLLM, and FreeToken. A node can run
all three at once, each model's backends pinned to their own cards, and the mesh
does not care which engine answers — a request goes to a free slot wherever one
exists.

**This is the real review of v2.1.0's contract, and the contract held.** Adding
these two engines touched the two engine packages and three blank imports, and
nothing else. `internal/config`, `internal/supervisor`, `internal/node`,
`internal/route` and `internal/proxy` are untouched by both. That was the
v2.1.0 claim, and it is now tested rather than asserted.

**Engines are named for the engine, never for a GPU vendor.** FreeToken runs on
CUDA today and may add AMD or Intel; vLLM already has a ROCm build. Nothing here
— package, config key, image name or prose — pairs an engine with a vendor, and
`Spec.Vendor` stays informational rather than a gate.

- **`internal/engine/vllm`** — `vllm serve` backends, ready when `/health`
  answers 200, occupancy scraped from the Prometheus text at `/metrics`. Counts
  are summed across data-parallel engines because the backend's load is the
  total; KV-cache occupancy takes the maximum, because it is a pressure signal
  and the engine closest to preemption is the one that makes the backend slow.
  A build that publishes no running-sequence gauge makes `Load` return an error
  rather than a zero: a zero would freeze "idle" into the mesh for a busy
  backend, while an error degrades visibly to the node's own in-flight count.
- **`internal/engine/freetoken`** — `ft serve` backends, one card per process,
  occupancy from `/v1/stats`. **Its readiness rule is the one to read twice:**
  FreeToken answers `/health` with 200 in *every* lifecycle state, including the
  minutes a frontier MoE model spends loading and any window a live cache
  rebuild takes it out of service. Both 503 every generation request. A probe
  that stopped at the status code would advertise the backend to the mesh and
  have every routed request come back 503, so the body is the rule and the
  reported phase reaches `/v1/status`.
- **Two images**, `docker/Dockerfile.vllm` and `docker/Dockerfile.freetoken`,
  with `make docker-vllm` and `make docker-freetoken`. The vLLM image drops the
  binary into vLLM's published image and clears its entrypoint, which otherwise
  launches an API server and never runs `CMD`. The FreeToken image installs the
  engine into its own virtualenv on a **devel** CUDA base, because the engine
  JIT-compiles kernels and needs `nvcc` at run time, not only at build time.
- **Compose examples for both**, which grant GPUs through CDI rather than the
  NVIDIA runtime. `nvidia-ctk runtime configure` restarts the Docker daemon and
  so bounces every other container on the machine; a generated
  `/etc/cdi/nvidia.yaml` does not. Neither image contains `nvidia-smi` or
  `libcuda` on purpose: the container runtime injects them from the host, so
  they always match the running driver.

### What was tested, and on what

The engines were written clean-room against the v2.1.0 documentation by someone
who did not read the foundation implementation — which is how three defects in
that documentation were found and fixed before this release rather than after.

Verified on **teddy** (3× RTX A4000, driver 595.91.07, CUDA 13.3, Docker 29.1.3):

- Both images build; `vllm 0.11.2+cu129` and `ft 0.1.2` run inside them; GPUs
  and `nvidia-smi` reach a container through CDI.
- **One node, both engines, live.** `vllm serve` on GPU 0 and `ft serve` on
  GPU 1, each reaching healthy with 4 slots at 8192 ctx, each answering a real
  completion through `/v1/chat/completions`.
- **FreeToken's readiness rule proved itself on contact.** During warmup the
  engine answered `/health` with HTTP **200** and `{"status":"loading",
  "phase":"warmup"}`, and the node correctly published zero slots for it. A
  probe that stopped at the status code would have advertised that backend and
  had every routed request come back 503.
- **The mesh spans three versions.** teddy on v2.2.0-beta1 joined the secured
  mesh alongside gb0 on v2.1.0 and gb1-gb4 on v2.0.0; gb1 sees both of teddy's
  models, their slots, their health and their request counters. C3, C4 and C5
  hold across all three at once.
- The full suite, the integration suites and `-race` are green. The node tests
  additionally run all three engines against fakes that assert the command line
  each engine generates, so the flags are exercised without a GPU.

**Still unproven: a production checkpoint.** The smoke test ran Qwen2.5-0.5B.
A4000 is Ampere, so the NVFP4 path and FreeToken's arch-specific kernel cache —
both Blackwell concerns — are untouched, and nothing here measures throughput.

## v2.1.2

- `scripts/setup-opencode.sh` writes the provider's display name in lower case,
  so a generated `opencode.json` groups its models under `viiwork`.

## v2.1.1

Documentation and sample configs only; no code changes.

- **Granite 4.1 becomes Granite 4.2 everywhere it is a recommendation or a
  sample.** The reference fleet has run 4.2 for a while and the 4.1 references
  were stale: the README model table and quick-start config, the migration
  guide's worked examples, and the `configs/granite-*` bench and test configs.
- **The download scripts are renamed and re-pointed**:
  `scripts/download-granite42-8b.sh` and `-30b.sh` fetch
  `ibm-granite/granite-4.2-{8b,30b}-GGUF`, the vendor's own repositories, rather
  than the third-party 4.1 mirrors they used to. Both repository names and both
  `Q4_K_M` filenames were checked against the Hugging Face API rather than
  guessed, because a wrong name here is a download that 404s.

- **The README now says what the reference fleet actually runs**, read from
  `/v1/capacity` rather than remembered: five models, their spread across hosts
  and their context per slot. The table below it stays what it was — an
  evaluation catalogue of everything benchmarked, deployed or not — which is why
  the two had drifted apart. `translategemma-27b-it` and `Ornith-1.5-35B-A3B`
  are in service and were documented nowhere; Laguna-XS-2.1 was labelled
  "deployed on the reference host" and is served by no host.

Past CHANGELOG entries keep their 4.1 references: they describe what shipped at
the time, and a changelog that rewrites its own history to match a later rename
is worse than one that reads slightly dated.

## v2.1.0

**The engine plugin foundation.** Adding an inference engine to viiwork is now
one package and one blank import. `internal/engine` stopped being a place where
engines happen to live and became a documented extension point: an engine owns
its own YAML block, its own defaults, its own validation and its own image, and
nothing in `internal/config`, `internal/supervisor`, `internal/node`,
`internal/route` or `internal/proxy` knows its name.

**No operator config file changes.** The `llamacpp:`, `vllm:` and `freetoken:`
blocks keep exactly the keys they had; what changed is who owns them. A v2.0.0
`viiwork.yaml` parses and validates identically, which is asserted against a
v2.0.0-era test config carrying all three blocks and against the shipped
example.

**llama.cpp on Radeon VII is the reference implementation**, not a special case.
Its option types moved into its own package, its "can run on CPU" exception
became a declared capability rather than a name compared in `internal/config`,
and it passes the same conformance kit any new engine would. That is a promotion:
the reference implementation is the one others are checked against.

- **`docs/adding-an-engine.md`**, the contract an engine is written against: the
  five methods and what each must guarantee, four optional capabilities found by
  type assertion, and — the section that saves the most time — what the node
  already does, so an engine author writes none of it.
- **`internal/engine/enginetest`**, a conformance kit an engine runs against
  itself. It is tested against a deliberately broken engine in a subprocess, so
  that "my engine passes" is evidence rather than decoration.
- **A report-only GPU binding check.** An engine that can say which card it
  bound is cross-checked against the host inventory, and a mismatch is reported
  and left alone: the backend is serving correctly, and taking it out of the
  mesh would trade a wrong label for a lost GPU. The failure it catches is
  otherwise silent — a backend pinned to the wrong card serves perfectly while
  the dashboard and the energy store bill a neighbour.
- **`Load` is handed its `Spec`**, and `Slots`/`CtxPerSlot` are documented as
  what the backend will *actually* serve rather than an echo of the config. The
  first cut of the contract said they "restate what the node asked for … so a
  clamped value is visible as a disagreement", which cannot be true — a
  disagreement needs two opinions — and left both fields unfillable by any
  engine that cannot observe them. Found by a clean-room spike that wrote two
  engines against the documentation alone; both independently reached the same
  unsound workaround, a map from backend address to the `Spec` `Command` saw,
  which misreports as soon as the node reassigns a port.
- **Contract C8**, the client API seam. `/v1/chat/completions`,
  `/v1/completions` and `/v1/embeddings` come from a registry rather than three
  string literals, so adding a client API shape later is a package rather than
  an excavation. There is no second dialect and none is planned. The
  OpenAI-compatible API stays native and pass-through: allocation counts on
  every proxy and router benchmark are unchanged, and a dialect is edge-only, so
  the mesh still forwards OpenAI whatever a client spoke.
- **Every Dockerfile moved under `docker/`.** The root `Dockerfile` became
  `docker/Dockerfile.rocm`: it always meant "llama.cpp for ROCm/gfx906" and said
  so nowhere, which with three engines coming is a trap. `make docker` still
  builds it.
- **The gfx906 fork build track is removed** — `Dockerfile.gfx906`,
  `make docker-gfx906`, `scripts/switch-node-build.sh`. It was retired on
  2026-08-30 with its record kept internally; its measurements were real (+3.0% sustained tok/s over a 4 h A/B soak) but its
  base was ~2000 tags behind, its architecture prune is what made it unable to
  load three of the fleet's five models, and the published repo was advertising
  a build no outside reader could make.
- **`scripts/setup-node.sh` is removed.** It wrote viiwork 1.x layouts that a v2
  node refuses, and its first prompt offered a choice between the ROCm image and
  the now-retired fork image. Copy `configs/docker-compose.v2.example.yaml` and
  `viiwork.yaml.example` instead; `docs/migrating-to-v2.md` converts a v1 host.

**Reviewed from the outside.** A clean-room spike wrote the vLLM and FreeToken
engines against these documents without reading the implementation, and
integration touched exactly two files outside the two engine packages — the
blank imports — which is the footprint this contract claims. It also found the
`Load` defect above, two places where the prose promised more than the code
does, and a live capture showing an engine serving 64,128 tokens of context
while advertising 1,048,576. The contract corrections are in this release; the
engines and the context fix are v2.2.

**Tested without an engine, a GPU or a network**, as everything here is: unit
tests, node tests against fake binaries, the race detector on the supervisor,
and before/after allocation benchmarks on the request path. The vLLM and
FreeToken engines, which are this contract's first outside consumers and its
real review, arrive in v2.2.0.

## v2.0.0

**viiwork 2.0.** One process per machine supervising every model on it, a mesh
that forms itself, and routing that follows free slots. The two betas put it in
front of a converted machine serving production traffic and of a second
implementation building against its contracts; what they found is fixed, and
this is that code called finished.

**This is a breaking release, and the break is the mesh protocol.** v2 nodes
gossip their membership on 7946 rather than polling a written list of peers
over HTTP, so a v1 node and a v2 node never see each other — a fleet converts
together, or runs as two meshes until the last machine is across. A v1
`viiwork.yaml` is refused at startup rather than guessed at, the Go module path
is `github.com/janit/viiwork/v2`, and `meshapi`'s wire types moved with the
protocol. `docs/migrating-to-v2.md` maps every key and covers rollback;
`viiwork-accept config` validates the new file while v1 is still serving. The
entries below under `v2.0.0-beta2`, `-beta1`, `-alpha.3`, `-alpha.2` and
`-alpha.1` are kept because they say why each part is the way it is.

### Since beta2

- **Dependencies are current.** The three direct dependencies —
  `hashicorp/memberlist` v0.6.0, `hashicorp/mdns` v1.0.7 and `gopkg.in/yaml.v3`
  v3.0.1 — were already at their latest releases. The indirect graph was not:
  `golang.org/x/net` moved v0.55.0 → v0.59.0, which clears GO-2026-5942 (a
  panic parsing a malformed SVCB or HTTPS DNS record). Nothing in viiwork calls
  it, but `mdns` is fed records off the LAN, so shipping a 2.0.0 with a known
  advisory in the graph was not worth the argument. `golang-lru` v0.5.0 →
  v1.0.2, `miekg/dns` v1.1.73, `hashicorp/go-metrics` v0.6.1, `x/sync`, `x/sys`
  likewise; `x/mod` and `x/tools` left the graph entirely. `armon/go-metrics`
  stays at v0.4.1 because later versions renamed the module path — v0.4.1 is
  the last release under the old one. `govulncheck` is clean.
- **The Go toolchain pin is 1.27.1** in `go.mod` and every Dockerfile, up from
  1.27.0 — fixes to the runtime, the compiler and `net/http`.
- **`viiwork-mcp` reported its version as `1.0.0`.** The string in the MCP
  `initialize` response was a literal, not the build stamp, so every assistant
  that connected to a viiwork cluster was told 1.0.0 — through the whole of
  viiwork 1.x and into 2.0. It is `main.version` now, `make mcp` stamps it like
  the node and the acceptance checker, and a test pins that it comes from the
  variable. It was the only hardcoded version left in the tree; every other
  surface — `/v1/status`, `/v1/cluster`, both dashboards, `viiwork-accept
  --version`, the image build args — already flowed from `scripts/version.sh`.
- **The README says what v2 breaks, above the fold.** A reader arriving at the
  repository met a feature tour and found out about the protocol change nine
  sections in, under Scripts.
- **`docker-compose.yaml.example` is gone from the repository root.** It was a
  v1 node — port 8080, bridged networking, no `pid: host`, no
  `stop_grace_period` — and `BUILDS.md` called it the stable-track example, so
  the one file a reader would copy was the one that produced a node that could
  not gossip, could not verify its GPUs and was killed mid-drain on stop.
  `configs/docker-compose.v2.example.yaml` is the single answer, which is what
  the README's Quick Start already copied.
- **`configs/viiwork.tensor-split.yaml.example` says it is v1 in its first
  line**, with the `gpus_per_backend` form beside it. It is the only remaining
  `.example` in a v1 vocabulary, and its own text invited comparison with the
  root example, which is v2.

### Not in this release

- `llamacpp` is the only engine. The vLLM and FreeToken engines land in v2.1.0.
- `scripts/setup-node.sh` and `deploy.sh` still write and drive v1 layouts.

## v2.0.0-beta2

Room in the mesh dashboard's backends table, which has to fit a whole fleet on
one screen. Two columns were spending width on things their own numbers already
said.

- **The GPU column is compact.** A tensor-split group reads `gpu-4+5` rather
  than `gpu-4 + gpu-5`: the repeated prefix was the widest thing in the table
  and said nothing new. GPU ids are also coerced to integers before rendering,
  since they are peer-supplied and that string is interpolated into the page.
- **The VRAM column has lost its bar.** A 46px meter sat beside
  `25.5G/32.0G`, showing the same ratio the numbers give. Only its warning
  survives, as the colour of the text — amber above 70% of the card, red above
  90% — so the signal is kept at no width. The Tokens column keeps its meter,
  where there is no second reading of the same thing.
- **The parts that decide who may do what are now covered by tests.**
  `internal/power`'s chassis control had none at all: the allowlist (no
  wildcard, no suffix matching, an empty list permitting nothing), the fixed
  action set, `Local` refusing to cut its own power before reaching
  `ipmitool`, and the diagnostic path that must never echo the BMC password.
  `internal/activity` went from a third covered to nearly all of it, and the
  mesh address check gained the NAT64 and IPv4-mapped cases that prove an
  address cannot be smuggled past a range check by encoding it in another form.
- **A member could put an alias in the table that no operator could.** The
  gossip merge validated the alias *name* but never the entry, while the local
  write path refuses an empty target ("target is required"). A live entry with
  no target is now ignored on merge too; a tombstone legitimately has none.
  Found by the repository's first fuzz targets, which cover the two entry
  points that consume bytes from another member — `Service.NotifyMsg` and
  `Service.MergeRemoteState` — and assert the table stays within its cap, holds
  no unnamed or unvalidated entry, and still marshals. 720,000 executions found
  nothing further.
- **`viiwork-mcp` pointed at the wrong port.** Its default was
  `http://localhost:8080`, which is viiwork 1's port and serves nothing on a v2
  fleet, so running it without `--url` or `VIIWORK_URL` only ever produced a
  connection refusal. Now 8086, in the flag help, the doc comment and
  `.mcp.json`. It also calls `meshapi.PathModels`, `PathCluster` and
  `PathChatCompletions` rather than repeating the strings, and has tests: it
  previously had none.
- **`mesh.Options` documents two things a second implementation lost time to.**
  `OnChange` may be called *before* `Start` returns — the dispatcher runs
  before memberlist does, and memberlist notifies about the local node while
  bootstrapping, so a handler reading something built from `Start`'s return
  value races its own assignment. And `TailnetSocket` and `LocalAPISocket` are
  not alternatives: the first turns discovery on, the second answers "what is
  my own tailnet address" and is needed even with discovery off. Both found by
  the gateway building against beta1; no behaviour changed.
- **Fixed a panic in the activity log.** `emit` sent to a snapshot of the
  subscribers taken under the lock and released before sending, while
  `Subscribe` closes a subscriber's channel when the log is at capacity. The
  two interleaving meant a send on a closed channel, which panics — a select's
  `default` case does not prevent that. Sends now happen under the lock, which
  cannot stall because they are already non-blocking. The capacity is 16 and a
  browser tab or a connected mesh-stream client is one each, so this was not a
  stress-only path. `TestEmitDoesNotPanicWhileSubscribersAreEvicted` reproduces
  it in 200 rounds against the old code.
- **Truncated prompts are cut on a rune boundary.** The 50,000-character cap is
  applied in bytes, which lands mid-character in any non-ASCII script — the
  normal case on a translation fleet — and the tail reached `/v1/prompts` as
  invalid UTF-8 for the JSON encoder to silently replace with U+FFFD.
- **The single-node dashboard escapes for attribute position too.** Its
  escaper set `textContent` and read back `innerHTML`, which leaves `"` and
  `'` untouched — safe between tags, unsafe inside an attribute, and it was
  used inside one (`class="status ..."`). A value carrying a quote would have
  closed the attribute and turned the rest into markup. Nothing reached it:
  that value is the node's own backend state, from a fixed vocabulary. Fixed
  anyway, along with an event type that went to the page unescaped and GPU ids
  that are now coerced to integers before being rendered as markup, so the
  page no longer depends on where its data happens to come from. `/mesh`,
  which does render other members' data, was already strict.
- **Endpoint paths are pinned** in `meshapi/wire_test.go`, for the same reason
  field names are: a consumer in another repository dials them or compares
  against them, so changing one silently breaks something that cannot be
  updated in the same commit. Only machine-to-machine paths are listed. The
  browser pages and `/v1/metrics`, which only the dashboard fetches, are
  deliberately left out — freezing a UI route in a package with no migration
  path would make an HTML URL a permanent commitment, and the boundary this
  contract draws is what nodes say to each other.
- The README describes viiwork as built *originally for* Radeon VII rather than
  *on* it: the config already accepts NVIDIA hardware and other engines, so the
  old phrasing read as a hardware requirement rather than as provenance.

Both dashboard changes are in `web/`, which `viiwork-nvidia` imports rather
than forking, so they reach that fleet view too.

## v2.0.0-beta1

**First public release of viiwork 2.** Everything below under `v2.0.0-alpha.3`,
`v2.0.0-alpha.2` and `v2.0.0-alpha.1` was developed privately and is released
together here; those entries are kept because they say why each part is the way
it is.

Beta rather than a release candidate because this is the first build outside
the fleet it was written on: one machine has been converted and is serving
production traffic, and `llamacpp` is the only engine. See the alpha.3 notes for
what shipped most recently, and `docs/migrating-to-v2.md` to convert a 1.x host.

## v2.0.0-alpha.3

### Acceptance tooling, a conversion guide, and three fixes from the first real node

**`viiwork-accept`** is a new command that checks a node and a mesh without
changing either: `config` validates a v2 file and summarises what it will run,
`ports serve`/`probe` prove gossip reaches a machine on tcp and udp, `join`,
`ready` and `gone` time a node in and out of the cluster, `models` exercises
content and tool calls per model, `saturate` overflows a model's local slots to
confirm the mesh takes the overflow, and `alias` checks a name resolves through
every entry point. It is read-only by design — it reads state and sends
inference requests, and never starts or stops anything.

**`docs/migrating-to-v2.md`** converts a host: the v1-to-v2 key mapping, a
worked example, mesh modes, and a step-by-step procedure that validates the new
file while v1 is still serving, so an invalid file is never discovered after the
old instances have stopped. `update.sh` and `rebuild.sh` now wait on
`:8086/health`.

**Fixes**

- **`/health` no longer reports a joining node as healthy.** The API listener
  starts before the mesh and the supervisor, so a node still joining — or one
  that cannot reach tailscaled, and so never will — answered 200 `"ok"` with no
  backends, indefinitely. The model count now comes from the running
  configuration rather than from the supervisor, so a machine with models
  configured and nothing serving answers 503. A node with no models configured
  is still healthy: a pure router is a valid node.
- **A pipeline can no longer be an alias target.** The alias table is
  replicated to every member; a pipeline runs only on the node that configures
  it, so such an alias could never resolve anywhere else. It is now refused in
  targets and fallbacks, and `--force` no longer creates one — previously the
  refusal message invited `--force`, which produced an alias that resolved
  `unavailable` forever.
- **A `[debug]` line escaped `VIIWORK_DEBUG`.** The think-disabled stream
  logged its scanner error unconditionally, and a client that stops reading
  ends a stream in error, so ordinary aborted generations wrote to the log on a
  per-request path in every deployment.

### Not in this release

- `llamacpp` is the only engine. The vLLM and FreeToken engines land in v2.1.0.
- `scripts/setup-node.sh` and `deploy.sh` still write and drive v1 layouts.

## v2.0.0-alpha.2

### One binary, one node per machine, a mesh that forms itself

viiwork 2 runs **one process per machine**. That node supervises every model
configured on the machine — a `models:` list replaces the v1 instance files —
and serves the API and every dashboard on **port 8086**, with membership gossip
on **7946** (tcp and udp). Per-model instance ports, `server.mesh_port` and the
port contention behind it are gone: every machine is `http://<machine>:8086`.

**The mesh forms itself.** Nodes find each other through tailscaled
(`mesh.network: tailnet`, the default), mDNS on a LAN (`mesh.network: lan`) or
`mesh.seeds`, so adding a machine means writing that machine's config and
nothing anywhere else, and a machine that stops leaves routing within seconds.
A mesh is either **secured** — `VIIWORK_MESH_SECRET`, base64 of 32 bytes, the
same everywhere: encrypted gossip and signed forwards — or declared **open**
with `mesh.open: true`. A node refuses to start with neither or both, and a
node in the other mode logs `mesh mode mismatch` instead of joining. Of two
processes started with the same node name, the newer one exits.

**Routing follows free slots.** Every node polls each member's `/v1/capacity`
once a second. A request runs on a local backend with a free slot, else goes to
the member with the most free slots, else waits in a FIFO queue on the node that
received it, for up to `routing.queue_timeout` (20 s). A member that refuses a
forward before its first byte is retried elsewhere and not picked again until it
reports fresh capacity. A receiving node admits a forward only into a free slot
and never forwards it again. Responses carry `X-Viiwork-Node` (where it ran),
`X-Viiwork-Origin` (where it arrived) and `X-Viiwork-Queued-Ms` when it waited.

**Aliases.** `viiwork alias set stable-coder Qwen3.8-27B --fallback granite-4.1-8b`
points a stable name at a real model across the whole mesh; `ls`, `rm`,
`revert`, `history`, `export` and `import` complete the command, which reports
when every member has the change. An alias resolves on the node that receives
the request, to its target if any member serves it, else to its first served
fallback, else 503. Aliases gossip between nodes and persist in
`node.state_dir`. Writes need a signature in a secured mesh and must come from
the node's own machine in an open one. `/v1/models` lists aliases with
`owned_by: alias`, and aliased responses carry `X-Viiwork-Alias` and
`X-Viiwork-Model`.

**Reload on SIGHUP.** `docker kill -s HUP viiwork` or `systemctl reload viiwork`
re-reads the config: added models start, removed ones drain, and a changed entry
restarts that model alone. An invalid file keeps the running configuration, and
changes outside `models` are logged as needing a restart.

**GPUs.** Backends are pinned with `ROCR_VISIBLE_DEVICES` or
`CUDA_VISIBLE_DEVICES`, inherited device variables removed first. Within a minute
of a backend turning healthy, the node checks with `rocm-smi` or `nvidia-smi`
that its processes hold the cards they were given, and takes a backend found on
another card out of service. Docker nodes need `pid: host` for that check;
without it the verdict is "unknown" and nothing is stopped. An `nvidia-smi`
telemetry collector joins the ROCm one, so dashboards and the energy store read
both vendors.

**Dashboards** keep their look on the new payloads. `/mesh` gains an aliases
section and backends per member, and `/chat` lists aliases beside models and
shows which node answered.

**Upgrading.** A v1 `viiwork.yaml` is refused at startup with
`v1 config: see docs/migrating-to-v2.md`. That guide maps every key — note that
`models[].context` is now **per slot** — and covers mesh modes, Docker and
systemd, large models (`startup_timeout`) and rollback.
`configs/docker-compose.v2.example.yaml` is a complete node. A clean stop drains
in-flight requests for up to `health.respawn_grace`, so give the container
`stop_grace_period: 90s`. v1 and v2 nodes do not form one mesh.

**Removed:** `server.mesh_port` and per-instance ports; `--section.key`
overrides on the command line (the config file is the only input); `balancer`
(routing is by free slots); `peers` (discovery is automatic);
`model.n_gpu_layers` and `health.evict_on_hard_failure`; the v1 packages kept
alongside alpha.1.

**Dependencies:** `hashicorp/memberlist` and `hashicorp/mdns` join
`gopkg.in/yaml.v3`. The binary links 16 modules; `go list -m all` lists 104,
most of them only in the new modules' own dependency graphs.

### Not in this release

- The vLLM and FreeToken engines follow later; `llamacpp` is the only engine.
- `scripts/setup-node.sh`, `deploy.sh`, `update.sh` and `rebuild.sh` still write
  and drive v1 layouts.

## v2.0.0-alpha.1

### Contracts for viiwork 2, no runtime change yet

The module path is now `github.com/janit/viiwork/v2`. This pre-release ships
the frozen contracts of the viiwork 2.0 design as compiled,
tested code so the engine, gateway and RouteMap work can build against them:
config v2 (`internal/config`), the engine interface (`internal/engine`), node
metadata (`mesh`), the wire types and headers (`meshapi`), and the alias table
with its merge rule.

The binary still runs v1. `cmd/viiwork` uses the v1 config and mesh packages,
moved unchanged to `internal/v1/config` and `internal/v1/meshapi`, until
2.0.0-alpha.2 switches it over. Contracts change only by bumping the alpha.

## v1.8.1

### Peer polling no longer stalls routing behind dead hosts

`Registry.PollOnce` polled peers one at a time, and a peer whose host is
powered off drops packets rather than refusing the connection, so each such
peer cost a full `peers.timeout`. A round therefore took *dead peers ×
timeout* — on an 11-instance fleet with 8 hosts down and a 5s timeout, about
40s against a configured 10s `poll_interval`, and the ticker simply dropped
the ticks it could not keep up with. For that whole window every peer's
reachability, model list and in-flight count stood still. A node that had
just died kept its routes, and because its last-polled in-flight count was
frozen low while the live backends filled up, `PickRoute` *preferred* it:
the mesh converged onto the dead node, and each request sent there waited in
`proxyToPeer` on a host that was never going to answer. That is the bimodal
latency seen on multi-homed models — a steady sub-second mode and a second
mode of 9–40s stalls on 10–20% of requests — and why a host serving only
single-homed models never showed it: its requests never took a peer hop.

Peers are now polled concurrently, so a round costs about one timeout
however many peers are dark, and a discovery round skips a verified peer
whose status poll just failed rather than running the timeout out again on
its cluster poll. The forwarding client bounds the TCP handshake to a peer
at 5s while keeping its 120s overall timeout, which a streaming completion
needs; a dial to a powered-off host previously ran to the kernel's own
connect timeout. On a three-node reproduction mesh with eight blackholed
peers, peer discovery went from 50s to 15s and a wedged node's p90 from
26.9s to 0.15s.

Requests dispatched inside the detection window — between a node going dark
and the next poll noticing, floored by `poll_interval` — can still stall.
Marking a peer unreachable write-through on a failed forward and retrying on
another route would close that, and is the intended follow-up.

## v1.8.0

### Open Chat from the mesh view, pinned to a host

`/mesh` gains an **Open Chat** section: one link per model, opening `/chat`
for that model in a new tab. `/chat` reads `?model=` and `?host=` from its
URL and reflects every change back into it, so a chat state is linkable; a
**backend** selector offers `mesh` (routing as before) or any host currently
serving the model, and each reply says where it ran.

Under it, `/v1/chat/completions`, `/v1/completions` and `/v1/embeddings`
accept `?host=<hostname>`, which narrows routing to that machine — several
co-located instances count as one host and are still balanced across.
Absent or `mesh` routes exactly as before. A host that does not serve the
model is a `404` naming both, never a quiet fallback to the mesh; a malformed
value is a `400`. The value is only compared against hostnames the node
already knows and is never dialled, so it cannot reach anything normal
routing could not. The query string already travels with a forward, so the
pin holds across a hop and works from `curl`. `peer.Route` gains a `Host`
field and `peer.FilterByHost` applies the pin.

## v1.7.0

### Mesh gossip: peers.hosts becomes a seed list

With `peers.gossip.enabled: true` and a shared `VIIWORK_MESH_SECRET` (at
least 32 bytes, environment only, never YAML), a node learns its peers'
peers transitively: one reachable address is enough to join the mesh, and
N×N peer configuration goes away. Off by default — with it off, behaviour
is byte-identical to v1.6.x, on the wire included.

Membership is proved, not assumed. Every mesh-to-mesh call carries an
HMAC-SHA256 proof (`X-Viiwork-Auth` and friends) over pinned canonical
strings, with a 120s skew window. Endpoints stay readable without it, so
browsers, the gateway and viiwork-nvidia are untouched; what a proof buys
is standing — only a verified peer's cluster report is believed, only a
validated address (IP literal, allowed ranges, strict port) is ever
dialled, the learned-peer intake is capped, and an adopted address is not
routed to or advertised onward until it proves membership on its own
status poll. Configured peers stay first-class with or without a proof,
which is what makes a mixed-version rollout safe.

`ClusterPeerInfo` gains `origin` (`config` or `learned`), additive and
omitempty. `require_forward_proof` (default off) upgrades the forgeable
`X-Viiwork-Forwarded` claim to a signature over method, path and body with
a replay-closing nonce cache; flip it on only once the whole fleet signs.

The registry's peer set is now an atomic snapshot rather than a plain
slice, so it can grow at runtime without racing the request path.

## v1.6.3

### The mesh event stream no longer writes to a finished response

`/v1/mesh/stream` runs one goroutine per peer plus a cluster-snapshot loop, and
all of them wrote to the HTTP response directly, serialised by a mutex. The
mutex made those writes mutually exclusive but said nothing about when they
*stop*: the handler could return while a producer was still mid-write, and
touching an `http.ResponseWriter` after the handler returns is a data race and
a violation of `net/http`'s contract.

It was reproducible — the race detector flagged it on roughly two runs in three
— and it had been shipped in every build since the mesh stream gained peer
fan-out.

The handler is now the only writer of its own response. Producers hand encoded
frames to it over a channel and never hold a reference to the response at all,
so the problem is gone by construction rather than by lifetime bookkeeping.

Waiting for the producers instead would have deadlocked, which is worth
recording: an SSE response must not carry a `WriteTimeout`, so a connected but
stalled client can block a write indefinitely — and the activity log closes the
oldest subscriber's channel when it hits its subscriber limit, which returns the
handler with the client still perfectly healthy. Waiting there would have hung
the request on a producer that could not finish.

**Upgrading:** nothing to do. No configuration, endpoint, wire field or on-disk
format change, and the stream behaves identically from a consumer's side.

## v1.6.2

### Builds stamp the version they actually are

`make build`, `scripts/update.sh` and `scripts/rebuild.sh` each derived the
version with `git describe --tags`. That is right in the public repository,
which is tagged at release. It is wrong in the development tree, which carries
no tags — they are created on the public repo at publish time — so describe
reported the newest tag it could still see.

The effect was that v1.5.3, v1.6.0 and v1.6.1 all built as `v1.5.2-N-g<sha>`,
and reported that on `/v1/status` and in the dashboard. The version an operator
reads off a misbehaving host was two releases stale.

`scripts/version.sh` now answers the question once for all three callers. An
exact tag still wins, so a release build from the public repository is
unchanged and prints exactly its tag. Otherwise the version comes from
`CHANGELOG.md`'s top heading — the one place a tagless tree knows what it is,
and a file that is updated as part of cutting a release, so it cannot drift the
way a tag the repo does not carry can. A short sha and a `-dirty` marker are
appended between releases, and a tree with neither git nor a changelog falls
back to `dev` rather than failing the build.

**Upgrading:** nothing to do, and no code changed — this is build tooling only.
Hosts rebuilt from this version onward will start reporting their real version;
one built earlier keeps whatever it was stamped with until it is rebuilt.

## v1.6.1

### `energy`: attribution is now swappable, for nodes that measure each card

`energy/doc.go` told an implementation that measures per-board power to supply
`AttrW` and `RawW` as the same value. `Recorder` gave it no way to do that — it
ran the whole-chassis split unconditionally.

That split is right when the node figure measures more than the GPUs do: fans,
CPU, drives and PSU losses are drawn whether or not a model is serving, and
charging them to a model would be wrong. It is meaningless when node power is
*itself* the sum of the per-card readings, because then any residual is not
overhead but idle draw on cards that exist to serve the resident model.

The failure was not a small skew. Idle floors fall back to the lowest current
reading when the store has no history, so on a fresh store an evenly loaded host
has no marginal power at all and **every card is attributed 0 W** — per-model
energy stays empty until a genuinely idle minute is observed, which a busy
inference node may not see for weeks.

- **`NewRecorderWithAttribution`** takes an `AttributeFunc` deciding how a
  bucket's node figure is split between cards.
- **`Direct`** is that function for a per-board producer: each card is charged
  what it drew, the shares sum to the node figure, and the baseline is honestly
  zero.
- **`NewRecorder` is unchanged**, in signature and in behaviour — it passes nil
  and gets the existing split. A test pins the two as byte-identical.

Everything around the attribution step stays shared, which is the point: the
per-minute averaging and the `CoveredS` accounting that keeps a restart
mid-bucket from being extrapolated to a full minute are exactly what you would
least want a second copy of.

**Upgrading:** nothing to do. Additive API, no configuration, endpoint, wire
field or on-disk format change, and what viiwork records is unchanged.

## v1.6.0

### The energy store is now a public package

`internal/energy` has moved to `github.com/janit/viiwork/energy`. It keeps a
durable per-host, per-model kWh history — node draw, per-GPU draw, and a split
of one between the models causing it — in a fixed-size on-disk store that never
grows past a couple of megabytes.

It moved for the same reason `meshapi` did in v1.5.3: the fleet has a second
implementation. `viiwork-nvidia` drives vLLM on CUDA hardware and reports the
same `energy_kwh_24h` to the same dashboard, and Go does not allow importing
`internal/` across module boundaries. The alternative was a second copy of the
ring, tier and model-table code — two independent producers of one binary
format, with nothing keeping them in step.

The seam that makes this work was already there. The package never runs a
command or reads a sensor; it takes a `NodeWattsFunc` and a `GPUReadingsFunc`
and knows nothing else about where power comes from. viiwork fills them from
`ipmitool` and `rocm-smi`, and another implementation fills them from
`nvidia-smi`.

Three things came with the move, because a format with two producers is not the
same object as a format with one:

- **The on-disk layout is documented as a contract.**
  `docs/energy-store-format.md` specifies it byte by byte — header, record
  layouts, the timestamp-derived slot rule, the model table, roll-up weighting
  — and states what may change and what may not. `energy/doc.go` covers the Go
  API.

- **A format mismatch is now refused rather than silently repaired.** Opening a
  store whose magic or record size disagrees with the running build used to
  recreate the file, which was a local annoyance with one producer and the
  destruction of a year of somebody else's history with two — indistinguishable,
  months later, from a node that had never been switched on. It now fails with
  an error naming the file, and leaves the bytes untouched. Changing a slot
  count or adding a GPU is *not* that kind of change: those are per-deployment
  configuration and still recreate the file, saying so in the log as before.

- **The store records what its node wattage actually measured.** A
  whole-chassis IPMI reading and a sum of GPU board power are the same bytes in
  the same field, and differ by hundreds of watts. A `source` file in the store
  directory now carries the same label the mesh publishes as `power_source`, and
  an absent one reads as unknown rather than as a default.

**Upgrading:** nothing to do. No configuration, no endpoint and no wire field
changed, existing stores are read as-is, and energy tracking stays off by
default. Anything importing `viiwork/internal/energy` — which nothing outside
this repository could — updates its import path.

## v1.5.3

### The mesh protocol is now a public package: `meshapi`

Everything a node publishes to other nodes and to the dashboard — the
`/v1/status` payload, the `/v1/cluster` snapshot, the activity event stream, the
prompt lookup, the endpoint paths — now lives in `github.com/janit/viiwork/meshapi`
instead of being spread across `internal/`. No wire format changed; this is the
same bytes on the network, defined in one importable place.

It moved because the mesh has a second implementation. `viiwork-nvidia` drives
vLLM on CUDA hardware and joins the same mesh and the same dashboard, and Go
does not allow importing `internal/` across module boundaries. Rather than let
a second copy of every struct drift on another repo's schedule, the contract is
published and both sides depend on it.

`internal/peer` and `internal/activity` keep their familiar names through type
aliases, so `peer.StatusResponse` and `meshapi.StatusResponse` are the same
type and no call site changed. What did change is that 215 lines of duplicated
definitions are gone.

Three things came with it that were previously implicit:

- **The activity message grammar is documented as wire format**, because that
  is what it is. A request event reads `"<model> → <destination>"` with a
  terminal suffix once it finishes, and every dashboard in the fleet
  reconstructs its in-flight rows by splitting that string and matching the
  terminal word — there is no server-side registry of running jobs anywhere.
  `meshapi.RequestStarted`/`RequestDone`/`RequestAborted` build the messages and
  `SplitRequestMessage`/`IsRequestTerminal` take them apart; `handler.go` and
  `balancer.Label` now go through them rather than spelling the format out.

- **The compatibility rules are stated and tested.** New fields are additive and
  `omitempty`, and absent is not zero — a consumer must read a missing number as
  "unknown", never as a measured zero. That is what lets a fleet whose machines
  are upgraded days apart render at all. `wire_test.go` pins every field name,
  so a rename fails the build rather than silently stranding a column on a host
  you did not upgrade.

- **The package is stdlib-only and self-contained**, which keeps the option of
  extracting it into its own module cheap should that ever be worth doing.

**Upgrading:** nothing to do. No configuration, no endpoint and no field
changed, and a node on this version is wire-compatible in both directions with
every node that predates it.

## v1.5.2

### The mesh dashboard has a fixed address: port 8086 on every host

`http://<any-host>:8086/` now serves the cluster view, and the number is the
same on every host in the fleet.

The cluster view was always served by every node; the problem was reaching one.
A host runs one viiwork instance per model, each on its own `server.port`, so
opening the dashboard meant knowing which instance was up on which host —
precisely what you do not have when something is wrong.

The port is **contended, not assigned**. Every instance asks for it at startup
and the OS gives it to exactly one; the rest keep asking every 15 seconds. So
it is up as long as *any* viiwork on that host is, it hands over on its own
when the instance holding it restarts, and it needs no designated node, no
per-host configuration and no reverse proxy. Which instance answers does not
matter — the mesh view is built from peer state every node already has.

A node reached on 8086 is an ordinary node in every other respect: only `/`
moves, so the page's own `/v1/mesh/stream`, `/v1/mesh/power` and `/prompt`
calls resolve against the same origin, and CORS applies as usual.

**Upgrading:** this binds a second port that previous versions did not, on by
default. Nothing else changes — `server.port` and the per-node dashboard are
untouched, and a host where something else already holds 8086 simply never
binds it and runs exactly as before. `server.mesh_port: 0` opts out;
`server.mesh_port: <n>` moves it. There is a matching `--server.mesh_port`
CLI override.

## v1.5.1

Documentation only, no code change.

- **New README screenshot**, showing the mesh dashboard as of v1.5.0: fleet
  totals, live power with 24-hour and 30-day energy, the per-host RAM strip,
  and the listen ports on model groups. The previous one predated all of it.

## v1.5.0

### Chassis power control from the mesh dashboard

Each host in the Fleet Power table can carry a power button. **Off by default**,
and there is no wildcard: only hosts named in `power.control.hosts` can be
targeted, by the dashboard or by anything else.

A running host is controlled in-band by the node living on it, with no
credentials — the mesh forwards the request to whichever node owns the target.
A host that is **powered off** has no node to ask, so reaching it needs BMC
credentials; without them it can be switched off but not back on, and the
button says so rather than failing. Hosts in the allowlist appear in the table
even when they are absent from the mesh, which is exactly the state a
powered-off host is in.

Guards, none of which is authentication: the allowlist, a confirmation prompt
naming host and action, and a node's refusal to power off its own host — that
would destroy the answer to the request and the page asking it, so its button
is disabled and the server refuses it too.

### Ports on model groups

Grouped by model, each backends group header lists the ports that model is
served on. Not shown when grouped by host, where the ports belong to different
models and listing them together would imply an addressing that does not exist.

### A 30-day energy total alongside the 24-hour one

The Fleet Power headline carries the rolling 30-day total at its far right,
opposite the live reading, and each host's row now has `now`, `24h` and `30d`
columns rather than one packed value. Two bare kWh figures side by side are
indistinguishable, so the columns are named once in a header instead of
repeating the window on every row.

Published as `energy_kwh_30d` beside `energy_kwh_24h`. It reads the day tier —
30 buckets against 720 hourly ones — and like the 24-hour figure it is a
whole-host number: group by `hostname` rather than summing across instances. A
store younger than a day reports the same value for both windows.

## v1.4.0

### Energy beside live power

The mesh dashboard's Fleet Power headline now reads `1,751 W / 12.4 kWh (24h)`
— what the fleet is drawing now, and what it has drawn over the rolling last
24 hours. Each host's row carries the same pair.

The figure rides on `/v1/status` and `/v1/cluster` as `energy_kwh_24h`, so the
dashboard reads it off the snapshots it already receives rather than polling a
new endpoint. It is a **whole-host** number like `power_watts`: the durable
store runs on one instance per host, so consumers must group by hostname rather
than summing across instances. It reads the minute tier, whose ring is exactly
24 hours, so the window and the retention are the same span.

Energy is opt-in per host while power is not, so the header says `· kWh from N`
whenever fewer hosts contribute energy than are reporting power — a total from
one host should not read as fleet-wide.

## v1.3.0

### Stale in-flight rows after a sleep or a background tab

The mesh and node dashboards reconstruct in-flight requests from the event
stream — a start event adds a row, a done event removes it — and nothing
replayed the events lost while a browser was away. A laptop waking from sleep,
or a tab throttled in the background, came back with rows that had finished
hours earlier and counted up in red forever.

Both streams now replay their event ring when the connection opens, marked
`"replay": true`, and both dashboards clear the reconstructed set on reconnect
and let the replay rebuild it. A gap longer than the ring is still not
recoverable, but the result is then a short count rather than invented work.
Opening the page mid-flight now also shows the jobs already running, which it
never did before.

If you consume `/v1/mesh/stream` or `/v1/activity/stream` yourself, see the
notes in `docs/api-integration.md`: rebuild on reconnect rather than carrying
state across, and deduplicate anything you display, since replayed events
repeat what a visible log already shows.

### Fleet totals on the mesh dashboard

GPUs busy, VRAM and host RAM across the whole mesh, as three readings above the
model list. All three are counted per host: `rocm-smi` reports every card on a
machine rather than only the ones an instance owns, so a naive sum over the
payload reported 110 GPUs for 50 actual cards on a fleet with co-located
instances.

Hosts now sort by name in the power rows, the stacked bands and the RAM strip,
instead of by value.

### Fixed

- **The single-node dashboard showed every activity line twice** once streams
  began replaying, because it also fetched `/v1/activity` separately. The fetch
  is gone; the stream carries it.
- **`stream reconnecting…` accumulated** on the mesh header, once per retry,
  while a network was down.

## v1.2.0

### Power probing, per-GPU wattage, and a durable energy store

Node power had been silently reporting 0 W across the whole gfx906 fleet, which
also kept cost tracking switched off — `cost.Tracker` gives up when power is
unavailable. Every Gigabyte board here answers `sdr type "Power Supply"` with
presence flags and no wattage, so the previous hardcoded command summed nothing
and reported a confident zero. The sampler now probes for a reading that is
actually above zero: DCMI first (the standardised whole-node reading), then the
`Power Supply` sensor class, then any Watts-valued sensor. `power.source` pins
it to `dcmi`, `sdr`, `sensor:<NAME>` or `none` if you would rather not probe,
and whichever source was adopted is logged and published as `power_source`.

`rocm-smi` is now also asked for per-GPU package power, with a fallback to the
original flags if that arg set is rejected — wattage is a bonus, and losing
utilisation and VRAM to gain it would be a bad trade.

On top of those, `internal/energy` keeps a durable per-host, per-model kWh
history: node draw, per-GPU draw, and a marginal-power split between the models
causing the load and the baseline a host draws just by being switched on. Off by
default; see *Energy History* in the README. Enable it on exactly one instance
per host — node wattage is a whole-host measurement.

### The mesh dashboard shows fleet power

`/mesh` gains a **Fleet Power** panel: the mesh total as a headline number, a
stacked graph with one band per host, and a table naming each host's draw and
which IPMI reading it came from. Grouped by host, the backends table also carries
each host's wattage on its group header.

It needs no configuration and adds no polling — the samples come off the cluster
snapshots the dashboard already receives. The window is since page load, capped
at 720 readings; it is a live view, not history.

Under it is a film strip of per-host RAM: one small sparkline per host, sharing
one time window, each scaled 0 to that host's total so height reads as memory
pressure. Host memory now travels on `/v1/status`, so the strip covers every
host rather than only the one serving the page.

Host memory used to be stripped from the pushed mesh snapshot, because an exact
figure moves every second on a live host and made the stream push a full
snapshot that often. It is now coarsened to 64 buckets with a deadband instead —
a bucket is under a pixel on the strip, and `/v1/cluster` still carries the exact
figures.

### Fixed

- **Cluster wattage counted multi-instance hosts several times.** A host running
  one viiwork instance per model reports the same whole-host BMC reading from
  each of them, and both dashboards summed the payload as it arrived — three
  times over on a three-tenant host. Both now key by hostname and count each
  host once.
- **Co-located instances appeared as two hosts.** `/v1/cluster` derived a peer's
  hostname from the address it is dialled on, but co-located peers are
  configured by IP, so one machine showed up under both its hostname and its
  address.
  The hostname the peer actually reports is now preferred, with the
  address-derived one kept as the fallback for peers too old to report one.
- **A single energy recorder left most of its host unattributed.** Recording
  runs on one instance per host, and that instance labelled only the GPUs it
  owns — one card in ten on a 10-GPU host. Model labels for a co-tenant's cards
  now come from the peer poll, which already carries `gpu_ids`, a model and a
  hostname.

## v1.1.1

### Prompt history depth is configurable, and defaults to 1000

```yaml
activity:
  prompt_history: 1000   # was a hardcoded 100
```

Memory scales with it — roughly the count times up to 100 KB, since prompt and
output are each truncated at 50 000 characters — so the default is about 100 MB
of worst-case headroom and realistically far less. A value below 1 falls back to
the default rather than producing a store that silently drops everything.

The number is no longer kept in two places. Each node publishes its capacity as
`prompt_history` on `/v1/status` and in `/v1/cluster` (under `local`, and per
entry in `peers`), and the mesh dashboard sizes its own list from the largest
value any node reports. Raise the config and the view follows. Nodes older than
v1.1.1 omit the field; consumers should read its absence as "unknown", not as
"keeps nothing".

### Fixed

- **The prompt page claimed a request had aged out when it had barely started.**
  A request is not necessarily in the store the instant its activity event
  reaches a browser, and the page is routinely opened from a row that is still
  running, but the first 404 was reported as permanent loss. A miss is now
  retried briefly before it is believed, and the three cases that were collapsed
  into one message — not yet recorded, genuinely evicted, node unreachable — say
  different things.
- **The page no longer strands a running request.** Output is written once, when
  the response finishes; the page now follows the request to completion instead
  of showing a half-empty page that a manual reload would have fixed.
- **The "aged out" message quoted a hardcoded 100** rather than the node's
  configured depth.

## v1.1.0

Mesh dashboard work, and the first release that lets a browser on another origin
talk to a node.

### Prompt history now records the output too

`/v1/prompts` and `/v1/mesh/prompt` return `output` and `elapsed_ms` alongside
the prompt. Same store as before: last 100 requests per node, in memory,
oldest-first eviction, nothing on disk, truncated at 50 000 characters per side.

- Capture tees the response bytes on their way to the client and parses once at
  the end. Nothing is decoded per token — that path is deliberately kept clear
  (see `BenchmarkCaptureWriter`, which separates the per-token write cost from
  the one-shot parse).
- What is recorded is what the client actually received, after think-block
  rewriting rather than before.
- Reasoning is kept and labelled, not folded into the answer. A thinking model
  with thinking enabled leaves `content` empty and puts everything in
  `reasoning_content`, so discarding it would blank the output for exactly the
  requests worth reading.
- A failed request stores its error body.
- A request whose prompt could not be extracted (multimodal content parts) now
  still gets an entry if it produced output.

### Full-page prompt view at `/prompt`

Replaces the dashboard's in-place modal. Rows in the Prompts list are ordinary
links with `target="_blank"`, so cmd-click, middle-click and *open in new tab*
all work — the workflow is fanning a batch of requests into background tabs and
reading them side by side, which a dialog cannot do. Each tab is titled with its
request id. The page shows prompt and output in separate panels with character
counts and a copy button each.

### Halt on the mesh dashboard

A header button (or `h`) freezes the whole view so rows stop moving while you
read or click them. It queues incoming events rather than merely skipping the
re-render: both client-side lists evict as they grow, so a frozen render over a
still-mutating store would leave rows on screen whose entries had already been
dropped underneath — and those rows are now links you are about to click. The
queue drains in arrival order on resume, capped at 1000 events.

### CORS

`server.cors` in `viiwork.yaml`. Ships allowing `*.ts.net`, `localhost`,
`127.0.0.1`, and literal Tailscale IPs (`100.64.0.0/10`,
`fd7a:115c:a1e0::/48`) — the deployment this project documents. A consuming
application's own origin is deployment-specific: add it to that node's
`viiwork.yaml`. `allow_origins: []` restores the previous behaviour of sending
no CORS header at all.

viiwork still authenticates nothing, so an origin allowlist is not protecting
the API from anyone who can already reach it — it stops a page in some browser
on your network from quietly driving your fleet through that browser's network
position. Keep the list short. Where a consumer has a backend of its own, a
server-side proxy is still the better answer: no allowlist entry needed, and it
can put authentication in front of an API that has none.

Two implementation details that were easy to get wrong and are pinned by tests:

- The SSE streams carry the allow header on their own `GET` response.
  `EventSource` is CORS-bound but sends no preflight, so an `OPTIONS` handler
  alone would have left `/v1/mesh/stream` unusable cross-origin.
- `OPTIONS` is answered ahead of routing. The router matches only GET and POST,
  so preflights previously fell through to 404 and no cross-origin POST could
  work. A refused preflight returns 403 rather than a bare 204, so a bad origin
  is diagnosable instead of looking like a dozen other failures.

### Fixed

- `make docker` now passes `VERSION` through to the build. The Dockerfile
  defaults `ARG VERSION=dev`, so without it the image reported `dev` from
  `/v1/cluster` and `/v1/status` no matter what the tree was tagged — worst
  precisely on a release build. `scripts/update.sh` and the gfx906 target
  already did this; this target was the odd one out.

## Upgrading

### To v1.5.0

Nothing changes on a node until you opt in. Power control is off by default and
has no wildcard: it does nothing until you name hosts.

```yaml
power:
  control:
    enabled: true
    hosts: [host-a, host-b]
```

That much controls hosts that are **running**, in-band, with no credentials. To
reach a host that is **powered off** you also need a `bmc` block with
credentials — see *Power control* in the README. Without it a host can be
switched off but not back on, and the dashboard shows a disabled button saying
so.

Enabling it is a real grant: **the API authenticates nothing**, so anything that
can reach a node can power off any host in that node's allowlist. Keep the list
to the hosts you actually want reachable this way. A node still refuses to power
off its own host, so a dashboard cannot kill the machine serving it.

New consumer-visible fields: `power_control` on `/v1/cluster` (absent unless
enabled), and `energy_kwh_30d` beside `energy_kwh_24h`.

### To v1.4.0

Nothing to do on a node, and nothing to change in a consumer. The one addition
is `energy_kwh_24h` on `/v1/status` and `/v1/cluster`, which appears only where
the energy store is enabled.

If you read it, treat it as a **whole-host** figure like `power_watts`: the
store runs on one instance per host, so group by `hostname` rather than summing
across instances. It covers the rolling last 24 hours, not the store's full
history.

### To v1.3.0

Nothing to do on a node. The change that matters is for anything consuming
`/v1/mesh/stream` or `/v1/activity/stream` in your own code: both now replay
their recent event ring when a connection opens, so a consumer that appends
every event it receives to a visible list will show the replayed ones a second
time. Deduplicate on node, request id, timestamp and message, and rebuild
reconstructed state on reconnect rather than carrying it across. See
`docs/api-integration.md` §6.

Dashboards served by viiwork already handle both.

### To v1.2.0

Nothing in this release changes behaviour on an existing deployment until you
opt in, and the API additions are all `omitempty` — a node on 1.2.0 meshes with
one on 1.1.x, each simply showing blanks for what the other does not report.

Two things are worth doing per host:

- **Give one container per host the BMC device** (`- /dev/ipmi0:/dev/ipmi0`) to
  get node wattage on the dashboard. Without it a host reads 0 W exactly as
  before, and cost tracking stays off, since it gives up when power is
  unavailable.
- **Enable the energy store on exactly one instance per host**, with a volume
  that outlives the container. Node wattage is a whole-host measurement, so
  enabling it on several instances of a multi-model host records the same draw
  several times over.

If you consume `/v1/cluster` from your own application, read the notes on
`hostname`, `power_watts` and `host_mem_used_mb` in `docs/api-integration.md`:
per-host figures must be grouped by hostname rather than summed across
instances, and host memory on the pushed stream is now coarsened.

**Rolling upgrade is safe, and a mixed fleet works.** A v1.1.0 node meshes with
v1.0.0 peers in both directions:

- v1.1.0 asking a v1.0.0 peer for a prompt gets a payload with no `output` or
  `elapsed_ms`; the page renders that as "no output recorded" rather than
  failing.
- v1.0.0 asking a v1.1.0 peer ignores the added fields.
- `/v1/status` is unchanged, so peer polling and routing are unaffected.

Upgrade the always-on node first and the rest at leisure.

**One behaviour change on upgrade:** CORS defaults are active as soon as a node
runs v1.1.0 — it will start answering preflights and sending
`Access-Control-Allow-Origin` for the origins listed above. Set
`server.cors.allow_origins: []` before rolling if you do not want that.

**No config migration is required.** Every new key has a default.

**Check what a node is running** with the `version` field of `/v1/cluster`. It
is absent on builds old enough to predate it, which is itself the answer.
