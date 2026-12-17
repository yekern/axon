#!/usr/bin/env bash
# Run the real RabbitMQ/NSQ/RocketMQ integration suite.
#
#   scripts/broker-integration.sh              # docker compose up + run + down
#   scripts/broker-integration.sh --no-compose # use AXON_TEST_* pointing at brokers
#   AXON_KEEP_BROKERS=1 scripts/broker-integration.sh
#
# Without broker environment variables the Go tests skip with explicit reasons;
# this script defaults the AXON_TEST_* values to the compose service ports.
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
COMPOSE_FILE="$REPO_ROOT/scripts/docker-compose.brokers.yml"
WAIT_SECONDS="${AXON_BROKER_WAIT_SECONDS:-90}"

run_tests() {
  cd "$REPO_ROOT"
  AXON_TEST_RABBITMQ_URL="${AXON_TEST_RABBITMQ_URL:-amqp://guest:guest@127.0.0.1:5672/}" \
  AXON_TEST_NSQ_NSQD="${AXON_TEST_NSQ_NSQD:-127.0.0.1:4150,127.0.0.1:4152}" \
  AXON_TEST_ROCKETMQ_ENDPOINT="${AXON_TEST_ROCKETMQ_ENDPOINT:-127.0.0.1:9876}" \
  AXON_TEST_ROCKETMQ_ACCESS_KEY="${AXON_TEST_ROCKETMQ_ACCESS_KEY:-}" \
  AXON_TEST_ROCKETMQ_SECRET_KEY="${AXON_TEST_ROCKETMQ_SECRET_KEY:-}" \
  go test ./queue/... -run '^TestBrokerIntegration' -count=1 -v "$@"
}

if [ "${1:-}" = "--no-compose" ]; then
  shift
  run_tests "$@"
  exit $?
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "docker not found; start brokers yourself and run: scripts/broker-integration.sh --no-compose" >&2
  exit 2
fi

cleanup() {
  local status=$?
  trap - EXIT INT TERM
  if [ "${AXON_KEEP_BROKERS:-0}" != "1" ]; then
    docker compose -f "$COMPOSE_FILE" down -v >/dev/null 2>&1 || true
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

docker compose -f "$COMPOSE_FILE" up -d

port_open() {
  local port="$1"
  if command -v nc >/dev/null 2>&1; then
    nc -z -w 1 127.0.0.1 "$port" >/dev/null 2>&1
    return $?
  fi
  (exec 3<>"/dev/tcp/127.0.0.1/$port") >/dev/null 2>&1
}

wait_port() {
  local name="$1" port="$2"
  local deadline=$((SECONDS + WAIT_SECONDS))
  until port_open "$port"; do
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "timeout waiting for $name on 127.0.0.1:$port" >&2
      docker compose -f "$COMPOSE_FILE" logs --tail=80 >&2 || true
      exit 1
    fi
    sleep 0.5
  done
}

wait_port rabbitmq 5672
wait_port nsqd1 4150
wait_port nsqd2 4152
wait_port rocketmq-namesrv 9876
wait_port rocketmq-broker 10911
# RocketMQ broker registers its route with the nameserver shortly after opening
# the remoting port; give it a brief settle window.
sleep 5

run_tests "$@"
