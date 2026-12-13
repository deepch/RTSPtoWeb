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

echo "== buildx: $PLATFORMS"
docker buildx build --platform "$PLATFORMS" -f "$ROOT/Dockerfile" "$ROOT"

echo "== local build and smoke run"
docker buildx build --load -t "$TAG" -f "$ROOT/Dockerfile" "$ROOT"
cid=$(docker run -d -p "127.0.0.1::$PORT" "$TAG")
trap 'docker logs "$cid" 2>&1 | tail -50; docker rm -f "$cid" >/dev/null 2>&1 || true' EXIT
hostport=$(docker port "$cid" "$PORT/tcp" | head -1 | sed 's/.*://')
url="http://127.0.0.1:$hostport"

code=000
for _ in $(seq 1 30); do
  code=$(curl -s -o /dev/null -w '%{http_code}' "$url/" || true)
  [ "$code" = "200" ] && break
  sleep 1
done
echo "GET / -> $code"
[ "$code" = "200" ] || { echo "FAIL: UI not served"; exit 1; }

code=$(curl -s -o /dev/null -w '%{http_code}' "$url/streams" || true)
echo "GET /streams -> $code"
case "$code" in 200|401) ;; *) echo "FAIL: /streams answered $code"; exit 1 ;; esac
echo "OK"
