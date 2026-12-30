#!/usr/bin/env bash
# Runs in the generator job. RUN=contract tests the queue adapter against the real
# service. Any other RUN sends the load, verifies it and saves the result.
set -euo pipefail
cd /lab
export SSL_CERT_FILE=/lab/ca.crt
out=$(mktemp -d)
mkdir -p "$out/$RUN"
exec > >(tee "$out/$RUN/log.txt") 2>&1
log=$!
# The bucket is mounted as a folder that is good for whole files and not for a
# log that grows, so everything is copied at the end, also after a failure.
save() {
  exec >&- 2>&-
  wait "$log"
  mkdir -p "$RESULTS/$RUN" && cp -R "$out/$RUN/." "$RESULTS/$RUN/"
}
trap save EXIT

if [[ $RUN == contract ]]; then
  TEST_PUBSUB_PROJECT=$PUBSUB_PROJECT TEST_PUBSUB_TOPIC=contract TEST_PUBSUB_SUBSCRIPTION=contract \
    ./queue.test -test.v -test.run '^TestPubSubContract$' -test.timeout 5m
  exit
fi

ulimit -n 65535 2>/dev/null || true
./loadgen -url "${API_URL%/}/v1/events" -out "$out" -run "$RUN" \
  -requests "$REQUESTS" -rate "$RATE" -connections "${CONNECTIONS:-512}"
./verify -dir "$out/$RUN" -every 10s -idle 3m
