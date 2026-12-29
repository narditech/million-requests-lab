#!/usr/bin/env bash
# One measured run against the local stack, from a clean database.
#   scripts/run.sh <queue|direct> <requests> <rate per second> [name]
# FAULT breaks something 5 s into the load:
#   kill-worker  SIGKILL to worker-1, started again 5 s later
#   freeze-db    PostgreSQL stops answering for 10 s
set -euo pipefail
cd "$(dirname "$0")/.."

export MODE=${1:?mode} DATABASE_URL=postgres://lab:lab@127.0.0.1:5432/lab
requests=${2:?requests} rate=${3:?rate} name=${4:-$MODE-$2-$3}

go build -o bin/ ./cmd/...
# This deletes the local lab data, volumes included, so that runs are equal.
docker compose down --volumes --timeout 5 >/dev/null 2>&1
docker compose up --detach --wait ${BUILD:---build} >/dev/null 2>&1

case ${FAULT:-} in
  '') ;;
  kill-worker) (
      sleep 5
      docker compose kill --signal SIGKILL worker-1
      sleep 5
      docker compose start worker-1
    ) >/dev/null 2>&1 & ;;
  freeze-db) (
      sleep 5
      docker compose pause postgres
      sleep 10
      docker compose unpause postgres
    ) >/dev/null 2>&1 & ;;
  *) echo "unknown FAULT: $FAULT" >&2; exit 2 ;;
esac

# The generator shares this machine with the server, so its self-test is off.
bin/loadgen -selftest=false -url http://127.0.0.1:8080/v1/events -run "$name" -requests "$requests" -rate "$rate" >/dev/null
status=0
bin/verify -dir "results/$name" >/dev/null || status=$?
wait
# Stopping prints the final counters of each worker.
docker compose stop worker-1 worker-2 >/dev/null 2>&1
docker compose logs --no-log-prefix worker-1 worker-2 api >"results/$name/server.log" 2>&1
grep final "results/$name/server.log" || true
jq -c '{run:.config.run, rate:.achieved_rate_per_second, sec:.seconds, failed:.failed_requests, outcomes:.outcomes_per_attempt, due:.latency_from_schedule}' "results/$name/client.json"
jq -c . "results/$name/server.json"
exit "$status"
