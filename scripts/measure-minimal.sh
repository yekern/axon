#!/usr/bin/env bash
# Measure dependency graph and binary size for the minimal API path versus the
# full framework stack (T83).
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO_ROOT"
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/axon-measure.XXXXXX")
trap 'rm -rf "$TMP_DIR"' EXIT

cloud_re='aliyun|tencent|huawei|minio|qiniu|rocketmq|nsqio|amqp091'
optional_re='redis/go-redis|golang-jwt|nicksnyder/go-i18n|aliyun|tencent|huawei|minio|qiniu|rocketmq|nsqio|amqp091'

count() { wc -l | tr -d ' '; }
matches() { grep -Ec "$1" || true; }

echo "== dependency counts =="
printf 'minimal package:             %s\n' "$(go list -deps ./minimal | count)"
printf 'root package (full):         %s\n' "$(go list -deps . | count)"
printf 'cmd (full):                  %s\n' "$(go list -deps ./cmd | count)"
printf 'cmd (-tags axon_core):       %s\n' "$(go list -tags axon_core -deps ./cmd | count)"
echo
echo "== optional stack matches in dependency graph =="
printf 'minimal package:             %s\n' "$(go list -deps ./minimal | matches "$optional_re")"
printf 'cmd (full) cloud/broker:     %s\n' "$(go list -deps ./cmd | matches "$cloud_re")"
printf 'cmd (-tags axon_core) cloud: %s\n' "$(go list -tags axon_core -deps ./cmd | matches "$cloud_re")"
echo
echo "== core-only test coverage (-tags axon_core) =="
go test -tags axon_core ./filesystem ./sms ./mail ./queue -count=1
echo
selected_tags='axon_core,axon_s3,axon_sms_aliyun,axon_mail_aliyun,axon_nsq'
echo "== per-domain driver dependency graph =="
for pkg in ./filesystem ./sms ./mail ./queue; do
	printf '%-14s full=%-4s core=%-4s\n' "$pkg" \
		"$(go list -deps "$pkg" | count)" \
		"$(go list -tags axon_core -deps "$pkg" | count)"
done
printf 'cmd (selected tags):         %s packages (%s)\n' \
	"$(go list -tags "$selected_tags" -deps ./cmd | count)" "$selected_tags"
printf 'cmd (selected tags) cloud:   %s\n' \
	"$(go list -tags "$selected_tags" -deps ./cmd | matches "$cloud_re")"
echo
echo "== binary sizes =="
go build -o "$TMP_DIR/axon" ./cmd
go build -o "$TMP_DIR/minimal" ./examples/minimal
go build -tags "$selected_tags" -o "$TMP_DIR/axon-selected" ./cmd
printf 'axon CLI (full cmd):         %s bytes\n' "$(stat -f %z "$TMP_DIR/axon" 2>/dev/null || stat -c %s "$TMP_DIR/axon")"
printf 'axon CLI (selected drivers): %s bytes\n' "$(stat -f %z "$TMP_DIR/axon-selected" 2>/dev/null || stat -c %s "$TMP_DIR/axon-selected")"
printf 'minimal API example:         %s bytes\n' "$(stat -f %z "$TMP_DIR/minimal" 2>/dev/null || stat -c %s "$TMP_DIR/minimal")"
