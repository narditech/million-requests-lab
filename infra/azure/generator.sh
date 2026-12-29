#!/usr/bin/env bash
# Runs in the generator job. RUN=contract tests the queue adapter against the real
# service. Any other RUN sends the load, verifies it and saves the result.
set -euo pipefail
cd /lab
out=${RESULTS:-/results}
mkdir -p "$out/$RUN"
exec > >(tee "$out/$RUN/log.txt") 2>&1
# This shell is the first process of the container. Without the wait, the
# container can end before tee writes the log.
log=$!
trap 'exec >&- 2>&-; wait "$log"' EXIT

if [[ $RUN == contract ]]; then
  TEST_SERVICEBUS_NAMESPACE=$SERVICEBUS_NAMESPACE TEST_SERVICEBUS_QUEUE=$CONTRACT_QUEUE \
    ./queue.test -test.v -test.run '^TestServiceBusContract$' -test.timeout 5m
  exit
fi

ulimit -n 65535 2>/dev/null || true
./loadgen -url "${API_URL%/}/v1/events" -out "$out" -run "$RUN" \
  -requests "$REQUESTS" -rate "$RATE" -connections "${CONNECTIONS:-512}"
./verify -dir "$out/$RUN" -every 10s -idle 3m
