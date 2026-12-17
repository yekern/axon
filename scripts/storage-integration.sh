#!/usr/bin/env bash
# Run the env-gated real cloud storage integration suite.
#
# scripts/storage-integration.sh                 # start bundled SeaweedFS S3 + run
# scripts/storage-integration.sh --no-compose    # use existing AXON_TEST_* env
# AXON_KEEP_STORAGE=1 scripts/storage-integration.sh
#
# S3/MinIO is the bundled target (SeaweedFS S3 is used because it is available
# in restricted registries; set AXON_TEST_S3_* to point at MinIO/AWS instead).
# OSS/COS/OBS/Kodo tests run only when their AXON_TEST_<PROVIDER>_* environment
# is also set; otherwise they skip explicitly. With --no-compose, no bundled S3
# defaults are forced: provide any AXON_TEST_<PROVIDER>_* credentials to run
# those providers, and unconfigured providers remain explicit skips:
#   AXON_TEST_OSS_ENDPOINT=... AXON_TEST_OSS_BUCKET=... \
#   AXON_TEST_OSS_ACCESS_KEY=... AXON_TEST_OSS_SECRET_KEY=... \
#   scripts/storage-integration.sh --no-compose
#   AXON_TEST_KODO_BUCKET=... AXON_TEST_KODO_ACCESS_KEY=... \
#   AXON_TEST_KODO_SECRET_KEY=... AXON_TEST_KODO_DOMAIN=... \
#   scripts/storage-integration.sh --no-compose
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
COMPOSE_FILE="$REPO_ROOT/scripts/docker-compose.storage.yml"
WAIT_SECONDS="${AXON_STORAGE_WAIT_SECONDS:-180}"

port_open() {
  local port="$1"
  if command -v nc >/dev/null 2>&1; then
    nc -z -w 1 127.0.0.1 "$port" >/dev/null 2>&1
    return $?
  fi
  (exec 3<>"/dev/tcp/127.0.0.1/${port}") 2>/dev/null
}

wait_s3_ready() {
  local deadline=$((SECONDS + WAIT_SECONDS))
  while true; do
    local code
    code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8333/ 2>/dev/null || true)
    if [[ "$code" == "200" || "$code" == "403" ]]; then
      return 0
    fi
    if ((SECONDS >= deadline)); then
      echo "timed out waiting for S3 endpoint on 127.0.0.1:8333 (last HTTP code: ${code:-000})" >&2
      docker compose -f "$COMPOSE_FILE" logs --tail=80 >&2 || true
      return 1
    fi
    sleep 1
  done
}

ensure_bucket() {
  local deadline=$((SECONDS + WAIT_SECONDS))
  while true; do
    local out
    out=$(docker compose -f "$COMPOSE_FILE" exec -T seaweedfs sh -c \
      'printf "s3.bucket.create -name axon-it\n" | weed shell -master=localhost:9333 -filer=localhost:8888' 2>&1 || true)
    if grep -qE 'created bucket|already' <<<"$out"; then
      return 0
    fi
    if ((SECONDS >= deadline)); then
      echo "timed out creating SeaweedFS bucket axon-it: $out" >&2
      return 1
    fi
    sleep 1
  done
}

run_tests() {
  cd "$REPO_ROOT"
  if [[ "${AXON_STORAGE_SKIP_DEFAULT_S3:-0}" != "1" ]]; then
    export AXON_TEST_S3_ENDPOINT="${AXON_TEST_S3_ENDPOINT:-127.0.0.1:8333}"
    export AXON_TEST_S3_BUCKET="${AXON_TEST_S3_BUCKET:-axon-it}"
    export AXON_TEST_S3_ACCESS_KEY="${AXON_TEST_S3_ACCESS_KEY:-minioadmin}"
    export AXON_TEST_S3_SECRET_KEY="${AXON_TEST_S3_SECRET_KEY:-minioadmin}"
    export AXON_TEST_S3_USE_SSL="${AXON_TEST_S3_USE_SSL:-false}"
  fi
  go test ./filesystem -run '^TestCloudStorageIntegration' -count=1 -v "$@"
}

if [[ "${1:-}" == "--no-compose" ]]; then
  shift
  AXON_STORAGE_SKIP_DEFAULT_S3=1 run_tests "$@"
  exit 0
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "docker not found; set AXON_TEST_* and run scripts/storage-integration.sh --no-compose" >&2
  exit 2
fi

cleanup() {
  if [[ "${AXON_KEEP_STORAGE:-0}" != "1" ]]; then
    docker compose -f "$COMPOSE_FILE" down -v >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

docker compose -f "$COMPOSE_FILE" up -d seaweedfs
wait_s3_ready
ensure_bucket

run_tests "$@"
