#!/usr/bin/env bash
# Check that every Go test file pairs with the source file it tests.
#
# The convention (see "Test Names and Regression Tests" in AGENTS.md):
#   - x_test.go and x_integration_test.go test x.go in the same directory.
#   - x_<os>_test.go (unix, windows, linux, darwin) tests x.go or x_<os>.go.
#   - suite_test.go, main_test.go, helpers_test.go, helpers_integration_test.go,
#     example_test.go, export_test.go, and doc_test.go are always allowed.
#   - A directory without non-test Go files is a test-only suite (for example
#     the e2e suites under test/), so its scenario files are allowed.
#   - testdata/ and fixtures/ directories, and .alint/, are not checked.
#
# Usage: hack/check-test-layout.sh [repository root]
set -euo pipefail

root=${1:-$(git rev-parse --show-toplevel)}
cd "$root"

# Files that do not follow the convention, each with the reason.
allowlist=(
	# Built only with the ownershipgc tag. It runs against a real API server
	# with a garbage collector (envtest has none) and tests owner reference
	# propagation across the Worktree controller, not one source file.
	"internal/controllers/repositories/worktree/ownership_gc_test.go"
)

is_allowlisted() {
	local f=$1 a
	for a in "${allowlist[@]}"; do
		[[ $f == "$a" ]] && return 0
	done
	return 1
}

has_source_files() {
	local d=$1 s
	for s in "$d"/*.go; do
		[[ -e $s && $s != *_test.go ]] && return 0
	done
	return 1
}

failures=()
while IFS= read -r f; do
	[[ -f $f ]] || continue
	d=$(dirname "$f")
	b=$(basename "$f")

	case "$b" in
	suite_test.go | main_test.go | helpers_test.go | helpers_integration_test.go | example_test.go | export_test.go | doc_test.go)
		continue
		;;
	esac
	is_allowlisted "$f" && continue
	has_source_files "$d" || continue

	base=${b%_test.go}
	base=${base%_integration}
	[[ -f $d/$base.go ]] && continue

	case "$base" in
	*_unix | *_windows | *_linux | *_darwin)
		[[ -f $d/${base%_*}.go ]] && continue
		;;
	esac

	failures+=("$f")
done < <(git ls-files --cached --others --exclude-standard -- '*_test.go' |
	grep -v -E '(^|/)(testdata|fixtures)/' |
	grep -v -E '^\.alint/' |
	LC_ALL=C sort)

if ((${#failures[@]} > 0)); then
	echo "These test files do not pair with a source file (x_test.go tests x.go):" >&2
	printf '  %s\n' "${failures[@]}" >&2
	echo "Move each test into the _test.go file of the source it tests, or see \"Test Names and Regression Tests\" in AGENTS.md." >&2
	exit 1
fi
