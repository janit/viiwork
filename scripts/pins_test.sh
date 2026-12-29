#!/usr/bin/env sh
# The engine pins live in docker/pins.env; the Dockerfiles' ARG defaults and
# the stamps in every binary must agree with it.
#
#	sh scripts/pins_test.sh
set -eu
cd "$(dirname "$0")/.."
. docker/pins.env
fail=0
check() {
	if [ "$2" = "$3" ]; then
		printf 'ok    %s = %s\n' "$1" "$2"
	else
		printf 'FAIL  %s = %s, pins.env says %s\n' "$1" "$2" "$3"
		fail=1
	fi
}
check "Dockerfile.rocm LLAMA_CPP_VERSION" "$(sed -n 's/^ARG LLAMA_CPP_VERSION=//p' docker/Dockerfile.rocm)" "$LLAMA_CPP_VERSION"
check "Dockerfile.colibri COLIBRI_VERSION" "$(sed -n 's/^ARG COLIBRI_VERSION=//p' docker/Dockerfile.colibri)" "$COLIBRI_VERSION"
check "Dockerfile.colibri COLIBRI_COMMIT" "$(sed -n 's/^ARG COLIBRI_COMMIT=//p' docker/Dockerfile.colibri)" "$COLIBRI_COMMIT"
check "Dockerfile.colibri-cuda COLIBRI_VERSION" "$(sed -n 's/^ARG COLIBRI_VERSION=//p' docker/Dockerfile.colibri-cuda)" "$COLIBRI_VERSION"
check "Dockerfile.colibri-cuda COLIBRI_COMMIT" "$(sed -n 's/^ARG COLIBRI_COMMIT=//p' docker/Dockerfile.colibri-cuda)" "$COLIBRI_COMMIT"
check "Dockerfile.basalt BASALT_VERSION" "$(sed -n 's/^ARG BASALT_VERSION=//p' docker/Dockerfile.basalt)" "$BASALT_VERSION"
check "Dockerfile.basalt BASALT_COMMIT" "$(sed -n 's/^ARG BASALT_COMMIT=//p' docker/Dockerfile.basalt)" "$BASALT_COMMIT"
check "Dockerfile.vllm VLLM_VERSION" "$(sed -n 's/^ARG VLLM_VERSION=//p' docker/Dockerfile.vllm)" "$VLLM_VERSION"
check "Dockerfile.freetoken FREETOKEN_VERSION" "$(sed -n 's/^ARG FREETOKEN_VERSION=//p' docker/Dockerfile.freetoken)" "$FREETOKEN_VERSION"
check "compose.freetoken FREETOKEN_VERSION" "$(sed -n 's/^        FREETOKEN_VERSION: "\(.*\)"$/\1/p' docker/compose.freetoken.yaml)" "$FREETOKEN_VERSION"
check "Dockerfile.freetoken CUDA_TAG" "$(sed -n 's/^ARG CUDA_TAG=//p' docker/Dockerfile.freetoken)" "${CUDA_VERSION}-devel-ubuntu24.04"
check "compose.freetoken CUDA_TAG" "$(sed -n 's/^        CUDA_TAG: //p' docker/compose.freetoken.yaml)" "${CUDA_VERSION}-devel-ubuntu24.04"
check "Dockerfile.colibri-cuda CUDA_TAG" "$(sed -n 's/^ARG CUDA_TAG=//p' docker/Dockerfile.colibri-cuda)" "${CUDA_VERSION}-devel-ubuntu24.04"
check "Dockerfile.colibri-cuda CUDA_RUNTIME_TAG" "$(sed -n 's/^ARG CUDA_RUNTIME_TAG=//p' docker/Dockerfile.colibri-cuda)" "${CUDA_VERSION}-runtime-ubuntu24.04"
check "Dockerfile.basalt CUDA_TAG" "$(sed -n 's/^ARG CUDA_TAG=//p' docker/Dockerfile.basalt)" "$CUDA_VERSION"
check "Dockerfile.fusion Python base" "$(sed -n 's/^FROM python:\(.*\)-slim$/\1/p' docker/Dockerfile.fusion)" "$FUSION_PYTHON_VERSION"
check "Dockerfile.strata STRATA_VERSION" "$(sed -n 's/^ARG STRATA_VERSION=//p' docker/Dockerfile.strata)" "$STRATA_VERSION"
check "Dockerfile.strata STRATA_COMMIT" "$(sed -n 's/^ARG STRATA_COMMIT=//p' docker/Dockerfile.strata)" "$STRATA_COMMIT"
check "Dockerfile.strata STRATA_KVX_COMMIT" "$(sed -n 's/^ARG STRATA_KVX_COMMIT=//p' docker/Dockerfile.strata)" "$STRATA_KVX_COMMIT"
check "Dockerfile.strata STRATA_KVX_PATCH_SHA256" "$(sed -n 's/^ARG STRATA_KVX_PATCH_SHA256=//p' docker/Dockerfile.strata)" "$STRATA_KVX_PATCH_SHA256"
check "Dockerfile.strata GFX906_ROCM_BASE" "$(sed -n 's/^ARG GFX906_ROCM_BASE=//p' docker/Dockerfile.strata)" "$GFX906_ROCM_BASE"
check "Dockerfile.rocm GFX906_ROCM_BASE" "$(sed -n 's/^ARG GFX906_ROCM_BASE=//p' docker/Dockerfile.rocm)" "$GFX906_ROCM_BASE"
check "Dockerfile.colibri GFX906_ROCM_BASE" "$(sed -n 's/^ARG GFX906_ROCM_BASE=//p' docker/Dockerfile.colibri)" "$GFX906_ROCM_BASE"
check "Dockerfile.strata-cuda STRATA_CUDA_IMAGE" "$(sed -n 's/^ARG STRATA_CUDA_IMAGE=//p' docker/Dockerfile.strata-cuda)" "$STRATA_CUDA_IMAGE"
v=${STRATA_VERSION#v}
# Upstream's image (<repo>:<version>-cuda13@sha256:...) or the local one
# scripts/build-strata-cuda-base.sh makes (strata-cuda-base:<version>).
tag=${STRATA_CUDA_IMAGE%%@*}
tag=${tag##*:}
check "STRATA_CUDA_IMAGE is STRATA_VERSION's" "${tag%-cuda13}" "$v"
case "$STRATA_CUDA_IMAGE" in
strata-cuda-base:*) ;;
*@sha256:*) ;;
*) check "STRATA_CUDA_IMAGE is held by digest" "no" "yes" ;;
esac
case "$STRATA_CUDA_ENGINE_SHA256" in
*[!0-9a-f]*) check "STRATA_CUDA_ENGINE_SHA256 is lowercase hex" "no" "yes" ;;
esac
check "STRATA_CUDA_ENGINE_SHA256 length" "${#STRATA_CUDA_ENGINE_SHA256}" 64
case "$STRATA_CUDA_Q4_LITE_SHA256" in
*[!0-9a-f]*) check "STRATA_CUDA_Q4_LITE_SHA256 is lowercase hex" "no" "yes" ;;
esac
check "STRATA_CUDA_Q4_LITE_SHA256 length" "${#STRATA_CUDA_Q4_LITE_SHA256}" 64
# The Dockerfile applies docker/strata/gfx906-<version>.patch exactly when it names one.
if grep -q 'gfx906-${STRATA_VERSION}.patch' docker/Dockerfile.strata; then
	check "gfx906 patch for STRATA_VERSION exists" "$([ -f "docker/strata/gfx906-$STRATA_VERSION.patch" ] && echo yes || echo no)" yes
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
./scripts/gobuild.sh ./cmd/viiwork "$tmp/viiwork" v0.0.0-pins
check "viiwork --build-info llama_cpp" "$("$tmp/viiwork" --build-info | sed -n 's/.*"llama_cpp":"\([^"]*\)".*/\1/p')" "$LLAMA_CPP_VERSION"
check "viiwork --build-info llama_cpp_macos_sha256" "$("$tmp/viiwork" --build-info | sed -n 's/.*"llama_cpp_macos_sha256":"\([^"]*\)".*/\1/p')" "$LLAMA_CPP_MACOS_SHA256"
case "$LLAMA_CPP_MACOS_SHA256" in
*[!0-9a-f]*) check "LLAMA_CPP_MACOS_SHA256 is lowercase hex" "no" "yes" ;;
esac
check "LLAMA_CPP_MACOS_SHA256 length" "${#LLAMA_CPP_MACOS_SHA256}" 64
exit $fail
