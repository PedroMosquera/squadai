#!/usr/bin/env bash
# Runs the tests of internal/cli in parallel processes, because they change HOME
# and the working folder and so cannot use t.Parallel.
# Usage: scripts/test-cli.sh [go test build flags, such as -race]
# PARALLEL sets the number of processes, 4 by default. PART=2 PARTS=4 runs the
# second quarter of the tests.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export tmp

go test "$@" -c -o "$tmp/cli.test" ./internal/cli
cd internal/cli
"$tmp/cli.test" -test.list . | awk -v part="${PART:-1}" -v parts="${PARTS:-1}" 'NR % parts == part % parts' > "$tmp/names"
[ -s "$tmp/names" ] || { echo "no tests in part ${PART:-1} of ${PARTS:-1}"; exit 1; }

run_group() {
  local log names status=0
  log=$(mktemp "$tmp/log.XXXXXX")
  names=$(IFS='|'; echo "$*")
  "$tmp/cli.test" -test.timeout=30m -test.paniconexit0 -test.run "^($names)\$" > "$log" 2>&1 || status=$?
  [ "$status" -eq 0 ] && return
  cat "$log"
  echo "exit status $status of: $*"
  return 1
}
export -f run_group

if ! xargs -n 5 -P "${PARALLEL:-4}" bash -c 'run_group "$@"' _ < "$tmp/names"; then
  echo "FAIL  internal/cli"
  exit 1
fi
echo "ok    internal/cli, $(wc -l < "$tmp/names" | tr -d ' ') tests, ${SECONDS}s"
