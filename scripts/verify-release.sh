#!/usr/bin/env bash
# T76 release verification gate: framework checks, generated-project smoke
# (build/test/migrate/seed/serve/endpoints/SIGTERM), and multi-instance
# integration entry (external Redis/DB/broker tests skip with explicit reasons).
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/axon-verify.XXXXXX")
APP_PID=""
REDIS_PID=""

log() { printf '[verify] %s\n' "$*"; }
fail() { printf '[verify] ERROR: %s\n' "$*" >&2; exit 1; }

wait_pid_quiet() {
  local pid="$1"
  if [[ -n "$pid" ]]; then
    wait "$pid" 2>/dev/null || true
  fi
}

stop_pid() {
  local pid="$1"
  if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
    kill -TERM "$pid" 2>/dev/null || true
    wait_pid_quiet "$pid"
  fi
}

cleanup() {
  local status=$?
  trap - EXIT INT TERM
  stop_pid "$APP_PID"
  stop_pid "$REDIS_PID"
  rm -rf "$TMP_DIR"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$REPO_ROOT"

log "framework: go build ./..."
go build ./...

log "framework: CGO_ENABLED=0 go build ./..."
CGO_ENABLED=0 go build ./...

log "framework: go vet ./..."
go vet ./...

log "framework: go test ./... -count=1"
go test ./... -count=1

if [[ "${VERIFY_SKIP_RACE:-0}" != "1" ]]; then
  log "framework: go test -race ./... -count=1"
  go test -race ./... -count=1
fi

log "build CLI and verification helper"
go build -o "$TMP_DIR/axon" ./cmd
go build -o "$TMP_DIR/verifyhelper" ./scripts/verifyhelper

log "generate project: axon new example.com/verify"
mkdir -p "$TMP_DIR/work"
(cd "$TMP_DIR/work" && "$TMP_DIR/axon" new example.com/verify)
PROJECT="$TMP_DIR/work/verify"

log "generated project: go mod tidy / go build ./... / go test ./..."
(cd "$PROJECT" && go mod tidy && go build ./... && go test ./...)
(cd "$PROJECT" && go build -o "$TMP_DIR/verify-app" .)
log "generated project: axon build cross linux/amd64 (CGO_ENABLED=0)"
(cd "$PROJECT" && "$TMP_DIR/axon" build --os linux --arch amd64 --output "$TMP_DIR/cross-dist")
test -s "$TMP_DIR/cross-dist/verify-linux-amd64"

if [[ -n "${AXON_TEST_REDIS_ADDR:-}" ]]; then
  REDIS_ADDR="$AXON_TEST_REDIS_ADDR"
else
  log "AXON_TEST_REDIS_ADDR not set: starting ephemeral miniredis for generated-project smoke only"
  "$TMP_DIR/verifyhelper" miniredis >"$TMP_DIR/miniredis.out" 2>"$TMP_DIR/miniredis.err" &
  REDIS_PID=$!
  for _ in $(seq 1 100); do
    if [[ -s "$TMP_DIR/miniredis.out" ]]; then
      break
    fi
    if ! kill -0 "$REDIS_PID" 2>/dev/null; then
      cat "$TMP_DIR/miniredis.err" >&2 || true
      fail "ephemeral miniredis failed to start"
    fi
    sleep 0.05
  done
  REDIS_ADDR=$(head -n 1 "$TMP_DIR/miniredis.out" | tr -d '\r')
  [[ -n "$REDIS_ADDR" ]] || fail "ephemeral miniredis did not print its address"
fi

log "generated project: migrate / seed against Redis $REDIS_ADDR"
(cd "$PROJECT" && AXON_APP_ENV=local AXON_REDIS_ADDR="$REDIS_ADDR" "$TMP_DIR/verify-app" migrate)
(cd "$PROJECT" && AXON_APP_ENV=local AXON_REDIS_ADDR="$REDIS_ADDR" "$TMP_DIR/verify-app" seed)

PORT=$("$TMP_DIR/verifyhelper" freeport)
cd "$PROJECT"
log "generated project: start serve on 127.0.0.1:$PORT"
AXON_APP_ENV=local AXON_REDIS_ADDR="$REDIS_ADDR" AXON_SERVER_HOST=127.0.0.1 AXON_SERVER_PORT="$PORT" "$TMP_DIR/verify-app" serve >"$TMP_DIR/serve.log" 2>&1 &
APP_PID=$!

BASE_URL="http://127.0.0.1:$PORT"
if ! "$TMP_DIR/verifyhelper" wait-http "$BASE_URL/healthz" "" 15; then
  cat "$TMP_DIR/serve.log" >&2 || true
  fail "generated serve /healthz not ready"
fi
if ! "$TMP_DIR/verifyhelper" wait-http "$BASE_URL/api/ping?name=verify" "verify" 15; then
  cat "$TMP_DIR/serve.log" >&2 || true
  fail "generated serve /api/ping not ready"
fi
if ! "$TMP_DIR/verifyhelper" wait-http "$BASE_URL/openapi.json" '"openapi"' 15; then
  cat "$TMP_DIR/serve.log" >&2 || true
  fail "generated serve /openapi.json not ready"
fi

log "generated project: SIGTERM serve and require exit 0"
kill -TERM "$APP_PID"
set +e
wait "$APP_PID"
SERVE_STATUS=$?
set -e
APP_PID=""
if [[ "$SERVE_STATUS" -ne 0 ]]; then
  cat "$TMP_DIR/serve.log" >&2 || true
  fail "generated serve exited with status $SERVE_STATUS after SIGTERM"
fi

log "multi-instance integration entry (unavailable external services/brokers skip with explicit reasons)"
cd "$REPO_ROOT"
set +e
go test ./integration -count=1 -v >"$TMP_DIR/integration.log" 2>&1
INTEGRATION_STATUS=$?
set -e
cat "$TMP_DIR/integration.log"
if [[ "$INTEGRATION_STATUS" -ne 0 ]]; then
  fail "multi-instance integration tests failed"
fi
log "integration skip list:"
if grep -q -- '--- SKIP:' "$TMP_DIR/integration.log"; then
  grep -B1 -- '--- SKIP:' "$TMP_DIR/integration.log" || true
else
  log "  (none)"
fi

log "real broker integration entry (RabbitMQ/NSQ/RocketMQ; unavailable brokers skip with explicit reasons)"
set +e
go test ./queue/drivers -run '^TestBrokerIntegration' -count=1 -v >"$TMP_DIR/brokers.log" 2>&1
BROKER_STATUS=$?
set -e
cat "$TMP_DIR/brokers.log"
if grep -q -- 'testing: warning: no tests to run' "$TMP_DIR/brokers.log"; then
  fail "real broker integration tests were not executed (no tests to run)"
fi
if [[ "$BROKER_STATUS" -ne 0 ]]; then
  fail "real broker integration tests failed"
fi
for spec in "RabbitMQ:AXON_TEST_RABBITMQ_URL" "NSQ:AXON_TEST_NSQ_NSQD" "RocketMQ:AXON_TEST_ROCKETMQ_ENDPOINT"; do
  broker="${spec%%:*}"
  env_name="${spec#*:}"
  test_name="TestBrokerIntegration${broker}"
  env_value=$(printenv "$env_name" || true)
  env_value=${env_value//[[:space:]]/}
  if [[ -n "$env_value" ]]; then
    if ! grep -qE -- "^--- PASS: ${test_name} \\(" "$TMP_DIR/brokers.log"; then
      fail "configured broker test ${test_name} did not pass (${env_name} is set)"
    fi
  else
    if ! grep -qE -- "^--- SKIP: ${test_name} \\(" "$TMP_DIR/brokers.log"; then
      fail "unconfigured broker test ${test_name} did not report SKIP (${env_name} is unset)"
    fi
  fi
done
log "broker integration skip list:"
if grep -q -- '--- SKIP:' "$TMP_DIR/brokers.log"; then
  grep -B1 -- '--- SKIP:' "$TMP_DIR/brokers.log" || true
else
  log " (none)"
fi

log "real cloud storage integration entry (S3/MinIO; optional OSS/COS/OBS/Kodo unavailable providers skip with explicit reasons)"
set +e
go test ./filesystem -run '^TestCloudStorageIntegration' -count=1 -v >"$TMP_DIR/storage.log" 2>&1
STORAGE_STATUS=$?
set -e
cat "$TMP_DIR/storage.log"
if [[ "$STORAGE_STATUS" -ne 0 ]]; then
  fail "real cloud storage integration tests failed"
fi
log "cloud storage integration skip list:"
if grep -q -- '--- SKIP:' "$TMP_DIR/storage.log"; then
  grep -B1 -- '--- SKIP:' "$TMP_DIR/storage.log" || true
else
  log " (none)"
fi

log "all verification checks passed"
