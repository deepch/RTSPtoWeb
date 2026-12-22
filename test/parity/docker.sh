#!/usr/bin/env bash
# Parity item 14: Docker image and multi-arch build.
#   1. docker buildx build for linux/386, amd64, arm/v6, arm/v7, arm64 (no push)
#   2. local single-arch build, run it, curl the UI and the API.
# Exit 77 = skipped (no docker). Env:
#   PARITY_DOCKER_PORT  container HTTP port (default 8083)
#   PARITY_PLATFORMS    override the platform list
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
PLATFORMS=${PARITY_PLATFORMS:-linux/386,linux/amd64,linux/arm/v6,linux/arm/v7,linux/arm64}
PORT=${PARITY_DOCKER_PORT:-8083}
TAG=rtsptoweb-parity:smoke

if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
  echo "SKIP: docker not available"
  exit 77
fi
if ! docker buildx version >/dev/null 2>&1; then
  echo "SKIP: docker buildx not available"
  exit 77
fi

# The default "docker" driver cannot build several platforms at once; use a
# temporary docker-container builder for that step.
BUILDER=rtsptoweb-parity-$$
docker buildx create --name "$BUILDER" --driver docker-container >/dev/null
cleanup_builder() { docker buildx rm "$BUILDER" >/dev/null 2>&1 || true; }
trap cleanup_builder EXIT

echo "== buildx: $PLATFORMS"
docker buildx build --builder "$BUILDER" --platform "$PLATFORMS" -f "$ROOT/Dockerfile" "$ROOT"
cleanup_builder
trap - EXIT

echo "== local build and smoke run"
docker buildx build --load -t "$TAG" -f "$ROOT/Dockerfile" "$ROOT"
cid=$(docker run -d -p "127.0.0.1::$PORT" "$TAG")
trap 'docker logs "$cid" 2>&1 | tail -50; docker rm -f "$cid" >/dev/null 2>&1 || true' EXIT
hostport=$(docker port "$cid" "$PORT/tcp" | head -1 | sed 's/.*://')
url="http://127.0.0.1:$hostport"

code=000
for _ in $(seq 1 30); do
  code=$(curl -s -o /dev/null -w '%{http_code}' "$url/streams" || true)
  case "$code" in 200|401) break ;; esac
  sleep 1
done
echo "GET /streams -> $code"
case "$code" in 200|401) ;; *) echo "FAIL: /streams answered $code"; exit 1 ;; esac

if [ "${PARITY_NO_UI:-}" = "1" ]; then
  echo "PARITY_NO_UI=1: UI check skipped (stage 6 not merged)"
else
  code=$(curl -s -o /dev/null -w '%{http_code}' "$url/" || true)
  echo "GET / -> $code"
  [ "$code" = "200" ] || { echo "FAIL: UI not served"; exit 1; }
fi
echo "OK"
