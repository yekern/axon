#!/usr/bin/env bash
# Measure package/file/function sizes and internal dependency fan-in/fan-out.
# T108 baseline for docs/architecture/package-boundaries.md.
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$REPO_ROOT"
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/axon-packages.XXXXXX")
trap 'rm -rf "$TMP_DIR"' EXIT

MODULE=github.com/yekern/axon
count() { wc -l | tr -d ' '; }

prod_total=0
test_total=0
while IFS= read -r f; do
	n=$(wc -l <"$f" | tr -d ' ')
	if [[ "$f" == *_test.go ]]; then
		test_total=$((test_total + n))
	else
		prod_total=$((prod_total + n))
	fi
done < <(find . \( -path './.git' -o -path './vendor' -o -path './node_modules' \) -prune -o -name '*.go' -print)

echo "== repository totals =="
printf 'go packages: %s\n' "$(go list ./... | count)"
printf 'production lines: %s\n' "$prod_total"
printf 'test lines: %s\n' "$test_total"
echo
echo "== package line/file counts (production sorted) =="
for d in $(find . \( -path './.git' -o -path './vendor' -o -path './node_modules' \) -prune -o -name '*.go' ! -name '*_test.go' -exec dirname {} \; | sort -u); do
	prod=$(find "$d" -maxdepth 1 -name '*.go' ! -name '*_test.go' -exec cat {} + 2>/dev/null | count)
	test=$(find "$d" -maxdepth 1 -name '*.go' -name '*_test.go' -exec cat {} + 2>/dev/null | count)
	files=$(find "$d" -maxdepth 1 -name '*.go' ! -name '*_test.go' | count)
	printf '%6s %5s %3s %s\n' "$prod" "$test" "$files" "$d"
done | sort -nr
echo
echo "== top production files =="
find . \( -path './.git' -o -path './vendor' -o -path './node_modules' \) -prune -o -name '*.go' ! -name '*_test.go' -print \
	| while IFS= read -r f; do printf '%6s %s\n' "$(wc -l <"$f" | tr -d ' ')" "$f"; done \
	| sort -nr | head -25
echo
echo "== top production functions (>=100 lines) =="
while IFS= read -r f; do
	awk -v file="$f" '
		/^func / { name=$0; start=NR }
		/^}/ { if (name != "") { len=NR-start+1; if (len >= 100) print len, file ":" start, name; name="" } }
	' "$f"
done < <(find . \( -path './.git' -o -path './vendor' -o -path './node_modules' \) -prune -o -name '*.go' ! -name '*_test.go' -print | sort) \
	| sort -nr
echo
echo "== internal package fan-out / fan-in =="
go list -f '{{.ImportPath}}|{{range .Imports}}{{.}} {{end}}' ./... >"$TMP_DIR/imports.txt"
awk -v mod="$MODULE" -F'|' '
{
	pkg=$1; sub(mod "/", "", pkg); if (pkg==mod) pkg="(root)";
	n=split($2, a, " ");
	out[pkg]=out[pkg]+0;
	for (i=1; i<=n; i++) if (index(a[i], mod)==1) {
		imp=a[i]; sub(mod "/", "", imp);
		if (imp != pkg) { out[pkg]++; dep[imp]++; }
	}
}
END {
	print "-- fan-out top 20 --";
	for (p in out) printf "%4d %s\n", out[p], p | "sort -nr | head -20";
	close("sort -nr | head -20");
	print "-- fan-in top 20 --";
	for (p in dep) printf "%4d %s\n", dep[p], p | "sort -nr | head -20";
	close("sort -nr | head -20");
}' "$TMP_DIR/imports.txt"
echo
echo "== key dependency counts =="
for pkg in ./minimal ./bootstrap ./bootstrap/options ./cmd; do
	printf '%-24s %s\n' "go list -deps $pkg" "$(go list -deps "$pkg" | count)"
done
