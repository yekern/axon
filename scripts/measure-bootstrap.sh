#!/usr/bin/env bash
# Measure bootstrap package size and dependency graph for the T101-T107 split.
set -euo pipefail
REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO_ROOT"

root_prod=0
root_test=0
for f in bootstrap/*.go; do
	if [[ "$f" == *_test.go ]]; then
		n=$(wc -l <"$f")
		root_test=$((root_test + n))
	else
		n=$(wc -l <"$f")
		root_prod=$((root_prod + n))
	fi
done
options_lines=$(wc -l <bootstrap/options/options.go | tr -d ' ')
root_total=$((root_prod + root_test))
bootstrap_go=$(wc -l <bootstrap/bootstrap.go | tr -d ' ')
reencrypt_go=$(wc -l <bootstrap/reencrypt.go | tr -d ' ')
bootstrap_test_go=$(wc -l <bootstrap/bootstrap_test.go | tr -d ' ')
deps_bootstrap=$(go list -deps ./bootstrap | wc -l | tr -d ' ')
deps_options=$(go list -deps ./bootstrap/options | wc -l | tr -d ' ')
deps_cmd=$(go list -deps ./cmd | wc -l | tr -d ' ')
if [[ -d bootstrap/internal ]]; then
	internal_pkgs=$(find bootstrap/internal -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')
else
	internal_pkgs=0
fi

echo "== bootstrap line counts =="
printf 'root total: %s\n' "$root_total"
printf 'root production (non-test): %s\n' "$root_prod"
printf 'root tests: %s\n' "$root_test"
printf 'bootstrap/options/options.go: %s\n' "$options_lines"
printf 'bootstrap.go: %s\n' "$bootstrap_go"
printf 'reencrypt.go: %s\n' "$reencrypt_go"
printf 'bootstrap_test.go: %s\n' "$bootstrap_test_go"
printf 'bootstrap/internal package count: %s\n' "$internal_pkgs"
echo
echo "== dependency counts =="
printf 'go list -deps ./bootstrap: %s\n' "$deps_bootstrap"
printf 'go list -deps ./bootstrap/options: %s\n' "$deps_options"
printf 'go list -deps ./cmd: %s\n' "$deps_cmd"
echo
echo "== largest bootstrap root files =="
wc -l bootstrap/bootstrap.go bootstrap/reencrypt.go bootstrap/bootstrap_test.go bootstrap/options.go
