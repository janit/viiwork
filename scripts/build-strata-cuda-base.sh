#!/usr/bin/env bash
# Builds the CUDA 13 Strata image docker/Dockerfile.strata-cuda sits on, at the
# release docker/pins.env names, and tags it STRATA_CUDA_IMAGE.
#
# Upstream publishes ready-made images (ghcr.io/niko1221/strata:<version>-cuda13)
# some time after a release; 0.2.14 and 0.2.15 had none. For such a release
# this makes the same image from upstream's own tooling (then STRATA_CUDA_IMAGE
# is strata-cuda-base:<version without v>), and trusts nothing it does not
# check:
#   - the source is cloned at the tag and must be exactly STRATA_COMMIT;
#   - the engine package comes from tools/docker/fetch-engines.py (docker/ up
#     to 0.2.15), which checks the
#     signed update feed, the archive's size and sha256, and every file's hash;
#     its archive sha256 must also be STRATA_CUDA_ENGINE_SHA256, and the
#     q4_lite shape engine's (Qwen4-35B-A3B) STRATA_CUDA_Q4_LITE_SHA256. The
#     other shape engines the feed has (hy4, inkling2, ling32) come too, checked
#     by the feed alone, as in upstream's own image;
#   - tools/docker/build.sh (upstream's) assembles the image. Since 0.2.16 it
#     carries engine/third_party/strata-gguf-py in its build context itself;
#     at 0.2.14 and 0.2.15 this script had to add it.
#
#   scripts/build-strata-cuda-base.sh
#
# Needs git, python3 and docker, and the internet. Nothing is pushed.
set -euo pipefail
cd "$(dirname "$0")/.."
. docker/pins.env

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

git clone --quiet --depth 1 --branch "$STRATA_VERSION" https://github.com/Niko1221/Strata "$work/src"
got=$(git -C "$work/src" rev-parse HEAD)
if [ "$got" != "$STRATA_COMMIT" ]; then
	echo "build-strata-cuda-base: $STRATA_VERSION is $got, docker/pins.env says $STRATA_COMMIT" >&2
	exit 1
fi

cd "$work/src"
[ -f tools/docker/build.sh ] || { echo "build-strata-cuda-base: no tools/docker/build.sh at $STRATA_VERSION; this script follows the 0.2.16 layout" >&2; exit 1; }
sha=$(python3 -I tools/docker/fetch-engines.py --release-tag "$STRATA_VERSION" --flavors cuda13 --list 2>/dev/null | awk -F'\t' '$1=="cuda13" {print $5}')
if [ "$sha" != "$STRATA_CUDA_ENGINE_SHA256" ]; then
	echo "build-strata-cuda-base: the feed lists the cuda13 engine as ${sha:-nothing}, docker/pins.env says $STRATA_CUDA_ENGINE_SHA256" >&2
	exit 1
fi
# --list prints the main engine only; the q4_lite package is picked the way
# fetch-engines.py picks it, from the same signature-checked feed.
qsha=$(python3 -I - "$STRATA_VERSION" <<'PY'
import importlib.util, sys
spec = importlib.util.spec_from_file_location("fetch_engines", "tools/docker/fetch-engines.py")
fe = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fe)
feed = fe.feedmod.fetch(f"https://github.com/Niko1221/Strata/releases/download/{sys.argv[1]}", fe.signing.load_trusted_keys())
q4 = fe.pick_shape(feed, "q4_lite", "cuda13", fe.pick(feed, "cuda13"))
print(q4.sha256 if q4 else "")
PY
)
if [ "$qsha" != "$STRATA_CUDA_Q4_LITE_SHA256" ]; then
	echo "build-strata-cuda-base: the feed lists the cuda13 q4_lite engine as ${qsha:-nothing}, docker/pins.env says $STRATA_CUDA_Q4_LITE_SHA256" >&2
	exit 1
fi
line=$(python3 -I tools/docker/fetch-engines.py --release-tag "$STRATA_VERSION" --flavors cuda13 --out "$work/pkgs" | awk -F'\t' '$1=="cuda13"')
pkg=$(printf '%s\n' "$line" | cut -f3)
[ -d "$pkg" ] || { echo "build-strata-cuda-base: no engine package" >&2; exit 1; }
# Columns 4 on are the model-shape engines (hy4, inkling2, ling32, q4_lite;
# an empty column for one the feed lacks). All go in, as in upstream's image:
# Qwen4-35B-A3B runs on q4_lite.
shapes=""
for col in 4 5 6 7; do
	d=$(printf '%s\n' "$line" | cut -sf$col)
	[ -n "$d" ] && [ -d "$d" ] && shapes="$shapes --shape-engine $d"
done
case "$shapes" in *q4-lite*|*q4_lite*) ;; *) echo "build-strata-cuda-base: no q4_lite shape engine in the feed" >&2; exit 1 ;; esac

# shellcheck disable=SC2086
sh tools/docker/build.sh --flavor cuda --engine "$pkg" $shapes --tag "$STRATA_CUDA_IMAGE"

# What was built must be what was pinned.
built=$(docker run --rm --entrypoint cat "$STRATA_CUDA_IMAGE" /opt/strata/terminal/COMMIT | tr -d '[:space:]')
if [ "$built" != "$STRATA_COMMIT" ]; then
	echo "build-strata-cuda-base: the image's COMMIT is $built, not $STRATA_COMMIT" >&2
	exit 1
fi
echo "built $STRATA_CUDA_IMAGE at $STRATA_COMMIT"
