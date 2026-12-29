#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

export GOPROXY=off GOTOOLCHAIN=local
unset DASHSCOPE_API_KEY
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
baseline=scripts/testdata/csv-v1/experiments/baseline.json
go build -o "$work/coding" ./examples/coding

# The demo saves both reports before checking its expected outcomes. Even
# on failure, try to print the candidate comparison for the CI log.
demo_status=0
"$work/coding" -out "$work/runs" >"$work/demo.log" || demo_status=$?
"$work/coding" -compare -gate "$baseline" "$work"/runs/experiments/compatible-*.json
if (( demo_status != 0 )); then
    exit "$demo_status"
fi

# An invalid archive or a broken CLI must not count as a detected regression.
status=0
"$work/coding" -compare -gate "$baseline" "$work"/runs/experiments/regression-*.json \
    >"$work/regression.json" 2>"$work/regression.err" || status=$?
if (( status != 1 )); then
    cat "$work/regression.err" >&2
    echo "Expected the compatibility regression to be rejected with exit 1, got $status" >&2
    exit 1
fi
echo "Offline checks passed. The compatibility regression was rejected." >&2
