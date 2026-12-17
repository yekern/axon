#!/usr/bin/env bash
# Verify optional driver build-tag matrix (T99).
set -euo pipefail
REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO_ROOT"

echo "== full default driver tests =="
go test ./filesystem/... ./sms/... ./mail/... ./queue/... -count=1

echo "== core-only tests =="
go test -tags axon_core ./filesystem/... ./sms/... ./mail/... ./queue/... -count=1

echo "== core-only full build =="
go build -tags axon_core ./...

echo "== core + selected optional drivers build =="
go build -tags 'axon_core,axon_s3,axon_sms_aliyun,axon_mail_aliyun,axon_nsq' ./...

echo "== full minus selected optional drivers build =="
go build -tags 'axon_no_s3,axon_no_rocketmq' ./...
