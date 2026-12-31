#!/usr/bin/env bash
# Compare build inputs and offline controls, without running live models.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd -P)
out=
groups=(A B C D E)
usage() {
    echo "Usage: bash scripts/check-v04-baseline.sh [--matrix new-directory [--reverse]] [candidate-commit]" >&2
    exit 2
}
if [[ ${1:-} == --matrix ]]; then
    (( $# >= 2 )) || usage
    out=$2
    shift 2
    if [[ ${1:-} == --reverse ]]; then
        groups=(E D C B A)
        shift
    fi
    [[ -n $out ]] || usage
fi
(( $# <= 1 )) || usage
baseline=304c842e5f148d641cffeb72dd891ff8b461dbad
candidate=$(git rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
if [[ -n $out ]]; then
    mkdir -m 700 -- "$out"
    out=$(cd "$out" && pwd -P)
fi
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
work=$(cd "$work" && pwd -P)
export GOWORK=off GOPROXY=off GOTOOLCHAIN=local GOFLAGS=
unset DASHSCOPE_API_KEY DASHSCOPE_BASE_URL REINS_TEST_DOCKER REINS_TEST_CONTEXT_LIVE REINS_MATRIX_DIR REINS_MATRIX_GROUP

# Snapshot just the benchmark sources and fixtures once, including new
# working-tree files. Never copy private run archives or SDK edits.
packages=(benchmarks/coding cmd/codingbench examples/coding)
for pkg in "${packages[@]}"; do
    mkdir -p "$work/harness/$pkg"
    cp "$pkg"/*.go "$work/harness/$pkg/"
done
mkdir -p "$work/harness/benchmarks/coding/matrix"
cp benchmarks/coding/matrix/*.go "$work/harness/benchmarks/coding/matrix/"
cp -R benchmarks/coding/{configs,testdata} "$work/harness/benchmarks/coding/"
controls=benchmarks/coding/baselines/v04-long-log
mkdir -p "$work/harness/$controls"
cp "$controls"/{reference,regression}.json "$work/harness/$controls/"
cp -R examples/coding/testdata "$work/harness/examples/coding/"

tests=(LongLog HistoricalLongLog RunBudgetApprovalBaseline FinishDecisions ToolDiagnosticsPublicPass RevisionBaseline
       LongLogControls RequestMetrics RequestMetricsArchive PairedEfficiency CodingBatchBudget BudgetCLIStopsBeforeNextRequest RunTokenThreshold)
pattern=$(IFS='|'; echo "^Test(${tests[*]})$")

check_sdk() (
    label=$1
    commit=$2
    git clone -q --shared --no-checkout "$root" "$work/$label"
    cd "$work/$label"
    git checkout -q --detach "$commit"
    for pkg in "${packages[@]}"; do
        mv "$pkg" "$work/$label-${pkg//\//-}"
        cp -R "$work/harness/$pkg" "$pkg"
    done
    git add -f -- "${packages[@]}"
    git ls-tree "$(git write-tree)" -- "${packages[@]}" >"$work/$label.trees"
    git diff --exit-code "$commit" -- . ':(exclude)benchmarks/coding' ':(exclude)cmd/codingbench' ':(exclude)examples/coding'
    # Select controls and optional tests by SDK capability.
    tags=()
    if ! grep -Eq '^[[:space:]]+MaxTokens[[:space:]]+int64' agent.go; then
        tags+=(reins_v03)
    fi
    if [[ ! -f window/policy.go ]]; then
        tags+=(reins_pre_window)
    fi
    if [[ ! -f repeat/hint.go ]]; then
        tags+=(reins_pre_repeat)
    fi
    if (( ${#tags[@]} )); then
        export GOFLAGS="-tags=$(IFS=,; echo "${tags[*]}")"
    fi
    echo "${GOFLAGS:-}" >"$work/$label.flags"
    binary="$work/codingbench-$label"
    go build -buildvcs=true -o "$binary" ./cmd/codingbench
    revision=$(go version -m "$binary" | awk -F= '/vcs.revision=/ {print $2}')
    if [[ "$revision" != "$commit" ]]; then
        echo "Unexpected SDK revision: $revision (expected $commit)" >&2
        exit 1
    fi
    echo "$label sdk=$revision harness=$(git hash-object "$work/$label.trees")"
    REINS_TEST_HISTORY=1 go test -count=1 -v \
        -run "$pattern" \
        ./benchmarks/coding ./examples/coding | tee "$work/$label.log"
    for name in "${tests[@]}"; do
        grep -q "^--- PASS: Test$name " "$work/$label.log" || exit 1
    done
)

go version
check_sdk baseline "$baseline"
check_sdk candidate "$candidate"
cmp "$work/baseline.trees" "$work/candidate.trees"

if [[ -z $out ]]; then
    exit 0
fi
image=golang:1.25-alpine
image_id=$(docker image inspect --format '{{.Id}}' "$image")
{
    go version
    echo "groups=${groups[*]}"
    echo "baseline=$baseline"
    echo "candidate=$candidate"
    echo "harness=$(git hash-object "$work/baseline.trees")"
    echo "$image=$image_id"
} | tee "$out/environment.txt"

# Pilot every group on the isolated follow-up before using Docker.
for pkg in examples/coding benchmarks/coding; do
    for group in "${groups[@]}"; do
        label=candidate
        if [[ $group == A ]]; then label=baseline; fi
        (
            cd "$work/$label"
            export GOFLAGS="$(cat "$work/$label.flags")"
            REINS_MATRIX_DIR="$out" REINS_MATRIX_GROUP="$group" go test -timeout=35m -count=1 -v -run '^TestV04Matrix$' "./$pkg"
        ) | tee "$work/matrix.log"
        grep -q '^--- PASS: TestV04Matrix ' "$work/matrix.log"
        [[ $(docker image inspect --format '{{.Id}}' "$image") == "$image_id" ]]
    done
done
