#!/bin/bash
#
# Fail when om or ox can call a function with a known vulnerability a later
# version of Go, or of a module, fixes.
#
# govulncheck alone fails on the vulnerabilities with no fix yet too, which
# nothing in this repository can settle: those are listed, and let go. So are
# the ones of the packages imported whose vulnerable functions are not called.
#
# The Go version scanned is the one of go.mod. The images are built with that
# one or a later one: their toolchain refuses an older one.

set -euo pipefail

report=$(mktemp)
trap 'rm -f "$report"' EXIT

# In json format, it exits 0 whatever it finds, and not 0 when it can not scan.
# It is built with the Go version it scans for: built with an older one, it can
# not read the code.
GOTOOLCHAIN=$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -format json ./cmd/om ./cmd/ox > "$report"

# A finding is said for each trace found: one line a vulnerability is enough.
called=$(jq -rs '
    (map(.osv // empty | {(.id): (.summary // "")}) | add // {}) as $summaries |
    [ .[].finding // empty | select(.trace[0].function) ] |
    group_by(.osv)[] | .[0] |
    [ (.fixed_version // "none"), .osv, .trace[0].module, $summaries[.osv] ] | @tsv' "$report")

fixed=$(awk -F'\t' '$1 != "none"' <<< "$called")
unfixed=$(awk -F'\t' '$1 == "none"' <<< "$called")

list() {
    awk -F'\t' '{ printf "- [%s](https://pkg.go.dev/vuln/%s) %s, fixed in %s: %s\n", $2, $2, $3, $1, $4 }'
}

{
    echo "### Known vulnerabilities om or ox can call, $(go env GOVERSION)"
    [[ -z $called ]] && echo "None."
    [[ -n $unfixed ]] && echo "No fix yet:" && list <<< "$unfixed"
    [[ -n $fixed ]] && echo "To fix, by an update of go.mod:" && list <<< "$fixed"
    true
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

if [[ -n $fixed ]]; then
    echo "::error::$(wc -l <<< "$fixed") known vulnerabilities have a fix: update go.mod"
    exit 1
fi
