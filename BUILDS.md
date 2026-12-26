# Builds

viiwork is one Go binary that supervises inference engines. An image is that
binary dropped into a base that carries an engine's runtime — viiwork compiles
against none of them, because it only ever spawns and supervises, so **pinning
the base image is how the inference stack gets pinned.**

One image per engine, all under `docker/`, each named for what it carries.

| Image | Dockerfile | Engine | Make target |
|---|---|---|---|
| `viiwork:latest` (a.k.a. `viiwork`) | `docker/Dockerfile.rocm` | `llamacpp` on ROCm / gfx906 | `make docker-rocm` (aliases: `make docker`, `make docker-stable`) |
| `viiwork-vllm:latest` | `docker/Dockerfile.vllm` | `vllm` | `make docker-vllm` |
| `viiwork-freetoken:latest` | `docker/Dockerfile.freetoken` | `freetoken` | `make docker-freetoken` |
| `viiwork-strata:latest` | `docker/Dockerfile.strata` | `strata` on ROCm / gfx906 | `make docker-strata` |
| `viiwork-strata-cuda:latest` | `docker/Dockerfile.strata-cuda` | `strata` on CUDA | `make docker-strata-cuda` |

**Named for the engine, never for a GPU vendor.** vLLM already has a ROCm build
and FreeToken may add AMD or Intel, so a second accelerator backend is a sibling
base image, not a fork — and `Spec.Vendor` is informational rather than a gate.

`make docker` builds the ROCm image. That is deliberate rather than historical:
Radeon VII is the core of this fleet, and the unqualified target pointing at it
is right. What was wrong before v2.1.0 was the *name* — a root `Dockerfile`
that silently meant "llama.cpp for gfx906" as though no other kind existed.

## `docker/Dockerfile.rocm`

Standard upstream llama.cpp from `ggml-org/llama.cpp`, pinned to a release tag
(currently `b13327`, after llama.cpp v1.0.0, which carries Kolibri-1, Qwen3.5/3.6/3.8 hybrid DeltaNet support,
MTP speculative decoding and Qwen4-35B-A3B, which needs `b12969` or later) and patched for the gfx906 FP8 header
incompatibility. Built on ROCm 7.14 from the community gfx906 image
(`GFX906_ROCM_BASE` in `docker/pins.env`), the base `Dockerfile.strata` uses.
Up to v2.13 it was `rocm/dev-ubuntu-24.04:6.2.4-complete`, the last AMD ROCm
with gfx906 libraries, but llama.cpp refuses ROCm older than 6.3 since
`b12414`, and Qwen4-35B-A3B needs `b12969`.

**`--no-mmap` is gone in `b11371`.** `--mmap`, `--no-mmap`, `--mlock` and
`--direct-io` were deprecated in favour of `--load-mode` and then removed; the
server now exits with `invalid argument`. The node's own no-mmap rule (a model
at least 80% of host RAM) asks the binary's `--help` and generates
`--load-mode none` or `--no-mmap` accordingly, so it works on either build.
An operator's own `--no-mmap` in `models[].args` is passed as `--load-mode none`
to a build that no longer reads it, so a config written for `b10437` keeps
working on a `b11371` image; every other arg is passed through as written.

**The pin must stay at or above `b10430`:** the Qwen3.8 quants were cut with it,
and the older `b9222` rejects that architecture at load time with "unknown model
architecture" rather than anything self-explanatory.

The FP8 patch is required because ROCm 6.2+ ships `<hip/hip_fp8.h>` for all
architectures, but gfx906 has no FP8 hardware and the header fails to compile.

Build: `make docker`. To try a different llama.cpp release, override the pin —
and check the architectures your models need, since an older tag can refuse them
at load:

```bash
docker build --build-arg LLAMA_CPP_VERSION=<tag> -f docker/Dockerfile.rocm -t viiwork .
```

## `docker/Dockerfile.vllm`

The binary dropped into vLLM's own published image, `vllm/vllm-openai`, pinned
by `VLLM_VERSION` (currently `v0.36.0`). Nothing is rebuilt: that image already
carries a matched torch, CUDA and kernel set, and rebuilding the stack is how
you end up with a torch that disagrees with the driver.

Two things about it are load bearing:

- **`ENTRYPOINT []`.** The base image sets an entrypoint that launches one vLLM
  API server. viiwork is the process that runs here, and it starts `vllm serve`
  itself, once per backend, with the flags the engine builds. Leave the
  entrypoint in place and `CMD` reads as arguments to that server instead.
- **`ARG VLLM_VERSION` is declared before the first `FROM`.** An `ARG` written
  after a `FROM` belongs to that stage only, and the runtime stage's `FROM`
  would expand it to empty and fail with `invalid reference format`.

Build: `make docker-vllm`. About a minute once the base image is pulled; the
base is roughly 25 GB.

## `docker/Dockerfile.freetoken`

Carried from `viiwork-freetoken`. There is no official FreeToken image, so the
engine is installed here into its own virtualenv on `PATH` — which is why the
build is slow (torch and its CUDA wheels) and the image is several GB.

- **It must be a *devel* CUDA base, not a runtime one.** FreeToken JIT-compiles
  its kernels on first use and needs `nvcc` on `PATH` **at run time**. A runtime
  base passes `docker build` and then fails on the first request.
- **The prebuilt kernel cache is best effort.** Upstream publishes a companion
  wheel whose `+cuXYZ` suffix must match the CUDA that *torch* was built for —
  not `CUDA_TAG`. The engine raises on a mismatch rather than falling back, so a
  wrong wheel is worse than none; no wheel is the ordinary case and the build
  continues.
- **`FREETOKEN_CHANNEL`** is `pypi` (a tagged release) or `nightly` (upstream's
  latest build of main, resolved and sha256-verified by
  `scripts/fetch-engine.py`). Nightly cannot be pinned — each publish deletes
  the previous wheels — so `FREETOKEN_COMMIT` makes a rebuild *fail* when the
  engine has moved rather than reproduce the old one. **Keep the image, not the
  build args**; `/opt/freetoken/engine.json` records the pair it holds.

Build: `make docker-freetoken`, off-peak.

### FreeToken 0.2.1 is the pin

`FREETOKEN_VERSION` defaults to `0.2.1`; 0.1.3 is still the floor, and Flint
needs 0.2.1. The kernel cache resolves to the published
`freetoken_kernel_cache-0.2.1+cu130` wheel. viiwork now also generates
`--enable-cache-report`, present since at least 0.1.3, so a FreeToken host
publishes a performance score. What an upgrading host has to check:

- **A GGUF with a fitting `*mmproj*.gguf` in its folder now builds the vision
  tower.** Add `--text-model-only` to `args:` for the text-only footprint.
- **GLM-5.2 FTWs from older builds load and route with a rounded bias.** Repair
  them with upstream's `scripts/ftw_hotfix.py`.
- **Add the two new cache volumes** from `docker/compose.freetoken.yaml` to an
  existing compose file, or each new container compiles again on its first
  request.

### FreeToken 0.2.0

`FREETOKEN_VERSION` moved to `0.2.0`, with 0.1.3 still the floor. The command
line viiwork generates is unchanged: every flag it passes (`--model`,
`--served-model-name`, `--host`, `--port`, `--moe-strategy`, `--memory-ratio`,
`--max-running-requests`, `--max-seq-len-override`, `--kv-reserve-tokens`) is
in 0.2.0's `ft serve`, and `/health` and `/v1/stats` are still where the probes
look. What an upgrading host has to check:

- **Old FTW checkpoints.** A Qwen3.5 / Qwen3.6 / Qwen3.8-27B FTW from an older
  build **loads without an error and answers wrongly** (its norm weights
  already hold the +1 that 0.2.0 now adds at run time). Experts converted with
  `--moe-backend fused` or `triton`, NVFP4 FTWs with fp16 global scales and
  Muse-Glimmer FTWs with a fused `qkvg_proj` are refused at load. Reconvert
  with `ft checkpoint`. HF checkpoints and GGUF files are not affected.
- **`FREETOKEN_API_KEY` in `ft serve`'s environment now turns authentication
  on.** The node already clears it for the backend (`FREETOKEN_API_KEY=`, which
  0.2.0 reads as unset) and refuses `--api-key` in `args:` and the variable in
  `env:` (v2.10.3, v2.10.4), so a node keeps probing and forwarding without a
  key. Behind a node older than v2.10.3, an inherited key would put every route
  but `/health` behind auth.
- **`--moe-strategy auto` no longer picks `hybrid`** from an `ft bench bw`
  profile, and profiles from older builds are ignored. A host that relied on it
  sets `moe_backend: hybrid` and reruns `ft bench bw --model <checkpoint>`.
- **0.2.0 serves GGUF files** (`ft serve --model <file>.gguf`; image input
  from GGUF came in 0.2.1). The node passes `models[].path` through as
  `--model`. The kernel cache resolves to the published
  `freetoken_kernel_cache-0.2.0+cu130` wheel. torch moves to 2.14.

### FreeToken 0.1.3 is the floor (viiwork 2.3.0)

`FREETOKEN_VERSION` defaults to `0.1.3` rather than to empty, so a rebuild
reproduces the inference stack instead of taking whatever PyPI has that day.
The floor is not advisory: 0.1.3 renamed `--moe-backend` to `--moe-strategy`,
viiwork generates the new spelling, and an older engine rejects it — every
backend on the node dies at load with an argparse error.

Upgrading an existing host is two flags and a checkpoint question:

- **`models[].freetoken.moe_backend` does not change.** The operator key keeps
  its name (C1 freezes the YAML an operator writes); only the generated flag
  moved. `--nvfp4-backend` in `args:` does have to become
  `--quant-backend moe.nvfp4=<kernel>`.
- **Multimodal checkpoints now build their vision tower by default**, which is
  the change most likely to take a backend down. Qwen3.6, Qwen3.8-Flash-Next,
  Gemma-4, GLM-5.3-Flash, MiniMax-M3 and Muse-Glimmer-30B serve images out of
  the box; `--text-model-only` in `models[].args` restores the text-only
  footprint. It also restores the *load*, because an FTW converted before its
  family served images holds no vision encoder and `ft serve` refuses it.
- **Some older FTW checkpoints need repairing** before 0.1.3 loads them at all
  — NVFP4 dense exports missing the `input_scale` their scheme declares, and
  Qwen3.8-Flash-Next, whose PLE table now lives beside the FTW. Reconvert with
  `ft checkpoint`, or patch in place with upstream's `scripts/ftw_hotfix.py`.
- **`ft checkpoint --device` and `ft bench bw --device` are gone**; both take
  `--gpu <uuid|index>`. This only affects scripts you run by hand — viiwork
  spawns neither, and still pins `ft serve` with `CUDA_VISIBLE_DEVICES` rather
  than the new `ft serve --gpu`, because the node has already narrowed the
  child to one card and two layers pinning one backend is how it lands on a
  neighbour.

None of this changes the kernel-cache step: the URL it builds from the
installed release resolves to the published
`freetoken_kernel_cache-0.1.3+cu130` wheel unchanged.

## `docker/Dockerfile.strata` and `docker/Dockerfile.strata-cuda`

[Strata](https://github.com/Niko1221/Strata) at the tag `STRATA_VERSION` pins in
`docker/pins.env` (currently `v0.2.44`), with `viiwork` added. Two files rather
than one with a build argument, because the gfx906 image compiles the engine
and the CUDA image does not, and the two lay Strata out differently: the
model's block and the JSON name different paths on each
([docs/models.md](docs/models.md#strata-one-moe-family-across-several-cards)
has the table).

**`Dockerfile.strata` is the gfx906 build** (Radeon VII, Instinct MI50 / MI60).

- **The base is a community image**, `mixa3607/rocm-gfx906:7.14-complete`
  (pinned by digest as `GFX906_ROCM_BASE` in `docker/pins.env`), the one
  upstream's own `docs/AMD_HIP.md` documents. AMD's ROCm no longer ships
  gfx906 libraries. Since v2.14.0 the llama.cpp image sits on the same base.
- **The checkout is `/opt/strata`**, built in place as `docs/AMD_HIP.md`
  does (`cmake -S engine`, since upstream moved the tree into `engine/`,
  `terminal/`, `tools/` and `docs/` at 0.2.16). The engine is
  `/opt/strata/build-906/strata`, the JSON's `exe`; the server is in
  `/opt/strata/terminal`, so `strata: {dir: /opt/strata/terminal}` and the
  JSON's `cwd` `/opt/strata/terminal`, as in the CUDA image (they were
  `/opt/strata` up to v0.2.15). Upstream's Terminal and engine packages are
  release archives this build does not make; the system Python with
  `terminal/requirements.txt` runs the server.
- **One patch at v0.2.44**, `docker/strata/gfx906-v0.2.44.patch`. Upstream has
  taken over the deferred-GDN and hipBLASLt guards earlier patches carried.
  Left are the exclusion of the R9700 (gfx1201) prefill GEMM
  (`prefill/gemm.cu`, `prefill/gemm_r9700.inc`); one guard in
  `src/core/dflash2.cpp` that takes the HIP branch on gfx906 too; aliases for
  `cudaMemset2DAsync` (`src/core/session.cpp`) and
  `cudaDevAttrIntegrated` (`src/kernels/cuda/qsa_select.cu`); HIP
  aliases in `strata_hip.h` for `cudaDeviceGetP2PAttribute`,
  `cudaDevP2PAttrNativeAtomicSupported` and `cudaDeviceGetPCIBusId`, which
  `src/core/peer_experts.cpp` (new after 0.2.18) calls, and for
  `cudaErrorInvalidValue` (`src/prefill/gdn_chunk.cu`, new after 0.2.23); and
  an include of the runtime in `kernels/kv_fp8.hpp` (new after 0.2.23), whose
  `__forceinline__` clang HIP does not define before the header as nvcc does.
  v0.2.18 built unpatched; up to v0.2.15 a patch carried the two
  stream-priority aliases `dflash2.cpp` needs, upstream since 0.2.17 (#6246).
  The Dockerfile copies and `git apply`s
  `docker/strata/gfx906-${STRATA_VERSION}.patch`; `scripts/pins_test.sh`
  checks that the file exists. Ninja runs with `-k 0`, so a release that needs
  more aliases lists every missing one in one build.
- **kv-export is applied too** (since v2.18.1, Strata 0.2.29): the
  `patches/kv-export.patch` of our overlay (github.com/janit/Strata, branch
  `kvx`) at `STRATA_KVX_COMMIT`, refused unless it is
  `STRATA_KVX_PATCH_SHA256`. Upstream has no session endpoints, so without it
  a gfx906 backend could not save or import a session (kv_share). Both
  engines, `build-906` and `build-906-q4`, are built from the patched tree.
  Move the pin with `STRATA_VERSION`: the overlay's `BASE` must be that tag.
- **The checkout is built twice.** `build-906/strata` is the release engine
  (Qwen3.8-Flash-Next and its family); `build-906-q4/strata` is the same tree
  at `-DSTRATA_GEOMETRY=q4_lite`, the engine for Qwen4-35B-A3B, which upstream
  ships as the separate `strata-q4-lite` package. Both use the one server in
  `terminal/`.
- **`-DSTRATA_BUILD_INKLING=OFF -DSTRATA_BUILD_INKLING2=OFF`.** The
  Inkling-2-Mini engine (0.2.19+) is on by default, and its subdirectory
  enables CUDA whenever `STRATA_ENABLE_CUDA` is on, which `STRATA_HIP_GFX906`
  turns on; configure then stops at "Failed to find nvcc". Upstream's own
  `docs/AMD_HIP.md` command fails the same way at v0.2.23. Only `strata` is
  built.
- **v0.2.23 served on gfx906 on 2026-11-29**: gb3, same model and layout as
  v0.2.18 below, JSON unchanged. Loaded in about 320 s; needles at 43k / 161k
  tokens and three back-to-back at 200k-203k all correct (prompt read 870 /
  988 / 966, 884, 866 tok/s, decode 40-44 tok/s), no GPU reset, no respawn.
  The image was built on gb3 itself (4 cores, about 10 minutes with the base
  cached); a `docker save` over the tailnet from another site ran at 0.6 MB/s.
- **v0.2.18 served on gfx906 on 2026-11-22**: gb3, Qwen3.8-Flash-Next
  IQ3_XXS as one backend on five Radeon VIIs at 150 W, 262,144 context, MTP.
  Loaded in about 330 s; needles at 117k / 148k / 200k tokens correct (prompt
  read 994 / 905 / 841 tok/s, decode 36-43 tok/s), then 33 minutes of
  back-to-back ~200k-token prompts with no GPU reset. The GPU hangs gb3 had
  under v0.1.40.1 (queue preemption failed, reset failed, host hung) are two
  bad cards, not the engine: one of them (`1c:00.0`) hung the same way under
  v0.2.18 too (`configs/private/gb3/README.md`). Upstream calls the gfx906 build
  community-tested: its maintainers have no gfx906 card. 0.2.16 replaced the
  ggml and llama.cpp matrix kernels with Strata's own (what is left of ggml is
  vendored under `engine/third_party`, so the build fetches nothing). v0.1.45
  served Qwen3.8-Flash-Next under viiwork on 2026-10-18, one backend on four
  Radeon VIIs and an MI60 (a 104k-token prompt read at 959 tok/s).
- The image has no group named `render`. Give the container the host's render
  group by number, as `docker/compose.strata.yaml` does (`RENDER_GID`); with
  the name the container does not start.

**`Dockerfile.strata-cuda` sits on upstream's CUDA image of the pin.**
`STRATA_CUDA_IMAGE` names upstream's `ghcr.io/niko1221/strata:<version>-cuda13`
by digest when it exists, as it does for v0.2.44; at v0.2.28 it did not
(2026-12-05), and the pin was the local `strata-cuda-base:0.2.28` (below). The image's
`/opt/strata/terminal/COMMIT` is normally `STRATA_COMMIT` (0.2.23's upstream
image read `199989c`, a build upstream had not published). `viiwork` is
added to it, as in `Dockerfile.vllm`; nothing else is compiled, and the legacy
builder works. Upstream publishes these images some time after a release,
and 0.2.14, 0.2.15 and 0.2.28 had none. For such a release `make docker-strata-cuda-base`
(`scripts/build-strata-cuda-base.sh`) makes the same image as
`strata-cuda-base:<version>`: it clones the tag, refuses anything but
`STRATA_COMMIT`, fetches the cuda13 engine package through upstream's
`tools/docker/fetch-engines.py` (signed feed, sizes and hashes checked; the
archive must also be `STRATA_CUDA_ENGINE_SHA256`) and the feed's shape engines
beside it (hy4, inkling2, ling32 and q4_lite, the last also checked against
`STRATA_CUDA_Q4_LITE_SHA256`), builds with upstream's `tools/docker/build.sh`,
and checks the image's `COMMIT`. Qwen4-35B-A3B runs on the q4_lite package,
`/opt/strata/components/shapes/q4_lite/engine/0.1.94-linux-x86_64-cuda-cuda13/`.

- **cuda13 needs NVIDIA driver 580 or newer.** Its engine is built for sm_75,
  86, 89 and 120 plus PTX: RTX 20 to 50 and the A4000.
- **The layout is upstream's 0.2 one**: the server and its Python in the
  Terminal (`strata: {dir: /opt/strata/terminal, python:
  /opt/strata/terminal/python/bin/python3}`) and the engine in a component
  package, `/opt/strata/components/engine/0.1.94-linux-x86_64-cuda-cuda13/`,
  which is the JSON's `exe` directory and its `lib_dirs`. With the 0.1.x
  paths (`/opt/strata`, `/opt/strata/.venv/bin/python`,
  `/opt/strata/engine/strata`) the backend dies at launch: **moving a CUDA
  node from v2.11.0-beta1's image means editing its `strata:` block and
  JSON in the same step.**
- **No curl and no `python3` on PATH.** A compose healthcheck has to use
  `/opt/strata/terminal/python/bin/python3` (urllib) instead.
- Served under viiwork on an RTX A4000 on 2026-10-24 (load about 50 s;
  chat, tool call and JSON output correct; decode 46 to 53 tok/s once the
  expert cache was warm, the same as the kv_share fork on the card beside
  it). It needs GPUs granted like the other two NVIDIA images (below).

What an operator will not guess, for either image:

- **The model is not in the image.** Mount the pack, the GGUF shards and the
  MTP layer, and write the Strata JSON config that `models[].path` names.
  Preparing a model is upstream's `setup.py`; viiwork does none of it.
- **With `STRATA_ARENA_MMAP=1` the first start writes a 24 GB `experts.bin`
  into the pack**, as root, and takes about 6 minutes instead of 3.5. The pack
  volume must be writable, and the JSON's `args` need `--pcie-frac 0`.
  Backends of one model share that file; two loaded used 36 GB of host RAM.
- Strata wants `ipc: host` and `ulimits.memlock: -1`; the compose example sets
  both.
- **Strata can cache conversations on disk.** The node keeps that off unless
  the JSON asks for it. To use it, mount a fast drive that takes much writing
  and name it with `--conversation-spill-dir`
  ([docs/models.md](docs/models.md#keeping-conversations-on-an-ssd-strata)).

`docker/compose.strata.yaml` is a whole gfx906 node on this image.

## Running either engine natively

Neither engine has to be in a container — `models[].vllm.binary` and
`models[].freetoken.binary` take an absolute path, so a virtualenv per engine
works and is the simpler shape for a FreeToken host. Two things bite, both
found bringing this up on teddy:

- **Python must be older than 3.15.** vLLM 0.32.0 requires `>=3.11,<3.15` (0.11.2
  required `<3.14`), and a host whose `python3` is newer cannot install it at all — pip reports only that
  no version satisfies the requirement, without saying why. `uv python install
  3.12` and `uv venv --python 3.12` is the quickest fix and touches no system
  package. Give each engine its own venv: they pull different torch builds.
- **FreeToken needs `ninja` and `nvcc` on the BACKEND's PATH**, not just yours.
  It shells out to both by name to JIT-compile kernels, and without them the
  backend dies with `FileNotFoundError: [Errno 2] No such file or directory:
  'ninja'` after the API server has already started — so the failure looks like
  a crash on first load rather than a missing dependency. viiwork passes
  `models[].env` to the child, so:

  ```yaml
  env:
    PATH: /opt/engines/freetoken/bin:/usr/local/cuda/bin:/usr/local/bin:/usr/bin:/bin
  ```

  This is the host-side twin of why `docker/Dockerfile.freetoken` needs a
  *devel* CUDA base: the toolchain is a run-time dependency, not a build-time
  one.

## GPU access for the two NVIDIA images

Neither image contains `nvidia-smi` or `libcuda`, deliberately: the container
runtime injects them from the host so they always match the running driver. A
copy baked in would be whatever was current on build day.

So the container must be granted GPUs explicitly. Two ways, and the choice
matters on a busy machine:

| | Needs | Restarts the Docker daemon |
|---|---|---|
| **CDI** | `nvidia-ctk cdi generate --output=/etc/cdi/nvidia.yaml` | no |
| nvidia runtime | `nvidia-ctk runtime configure --runtime=docker` | **yes** — bounces every container on the host |

CDI is the better default. Docker 25+ reads `/etc/cdi` and `/var/run/cdi`
natively; `docker info` lists them under "CDI spec directories". Then:

```bash
docker run --rm --device nvidia.com/gpu=all viiwork-vllm nvidia-smi
```

`docker/compose.vllm.yaml` and `docker/compose.freetoken.yaml` use the compose
spelling of the same thing, which needs `capabilities` alongside `device_ids`:

```yaml
deploy:
  resources:
    reservations:
      devices:
        - driver: cdi
          capabilities: [gpu]
          device_ids: ["nvidia.com/gpu=all"]
```

Both compose files also set `ipc: host` — required for vLLM tensor parallelism,
whose shards talk over shared memory — and mount `node.state_dir` as a host
directory so the alias table survives recreating the container. The FreeToken
one additionally mounts the JIT kernel caches (`~/.triton`,
`~/.cache/flashinfer`) and the model cache: without those volumes every new
container recompiles kernels on its first request and re-downloads weights.

## Test images

A bring-up that only needs a **newer upstream llama.cpp** needs no Dockerfile of
its own: `docker/Dockerfile.rocm` takes the ref as a build argument, and any tag
or branch `git clone --branch` accepts will do.

```bash
docker build --build-arg LLAMA_CPP_VERSION=master \
  --build-arg VERSION=$(scripts/version.sh) \
  -t viiwork:llama-master -f docker/Dockerfile.rocm .
```

That image ships `llama-server` and `llama-perplexity`; it does not build
`llama-cli`, which viiwork never runs. For an interactive smoke test, use
`llama-server` directly.

`docker/test/` holds one-off images for what the build argument cannot reach —
today `Dockerfile.k2-test`, which builds a fork at a pinned commit. Same-week
architectures sometimes need an *unmerged* llama.cpp rather than a current one;
pin the PR head in a dedicated test Dockerfile rather than tracking `master`,
and re-pin to a release tag once it merges. They are not part of any release.

The earlier `Dockerfile.qwen-test` and `Dockerfile.granite-test` were
`Dockerfile.rocm` with the ref set to `master` and were removed in favour of the
command above.

## The gfx906 fork track is retired

Until v2.1.0 this file described a second first-class build: `viiwork:gfx906`,
a gfx906-specialised fork of llama.cpp with unused architectures, quant formats
and backends stripped out. It was **retired on 2026-08-30** and removed from
this repo in v2.1.0.

It is worth saying why, because the numbers were good: a 4 h A/B soak measured
**+3.0 % sustained tok/s** with bounded RSS and flat VRAM over 5455 requests.
What killed it was not performance. The fork's base was ~2000 build tags behind,
and the architecture prune that produced the win is exactly what made it unable
to load three of the fleet's five models. No host ran it, and the published repo
advertised a build track that no outside reader could build, because
`Dockerfile.gfx906` needed a `--build-context` pointing at a fork tree that was
never cloned.

The full record — measurements, the phase-2 kernel hard-stop, what was salvaged
— is kept with the project's internal notes rather than here.

Two things still reference the retired image and are left as historical
benchmarking apparatus rather than swept up: the v1 compose files in the
unpublished `configs/private/v1-archive/` and the A/B arms in
`bench-harness/run_feature_soak.sh` and `run_overnight_soak.sh`. They need an
image this repo no longer builds.

## Repo conventions

- **Every Dockerfile lives under `docker/`**, with test images under
  `docker/test/`. Nothing builds from the repo root: `docker build .` with no
  `-f` will not find a Dockerfile, and `make docker` is the documented path.
- `docker-compose.yaml` is the active per-node compose file at the repo root
  (gitignored; copy it from the example below).
- `configs/docker-compose.v2.example.yaml` is the example the README's Quick
  Start copies. It is a whole v2 node: host networking, `pid: host` for the
  on-GPU check, the state directory, and the stop grace a clean drain needs.
- The v1 benchmark and experiment layouts (one `viiwork.*.yaml` and one
  compose file per model) are refused by a v2 node. They are kept, unconverted,
  as benchmark provenance in `configs/private/v1-archive/` together with the
  v1 helpers that drove them (`deploy.sh`, `run-qwen*-test.sh`); that directory
  is never published. A v2 layout is a `models:` entry in the machine's one
  `viiwork.yaml` — see `docs/migrating-to-v2.md`.

## See also

- `docs/adding-an-engine.md` — how an engine and its image get added
- `docs/models.md` — what Strata measured on Radeon VII, and its config
- `bench-harness/README.md` — the harness that produced the numbers above
