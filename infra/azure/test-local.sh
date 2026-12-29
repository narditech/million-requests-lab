#!/usr/bin/env bash
# What can be tested without an Azure account, on this machine:
#   1. the real images, built by lab.sh, with Cosmos DB replaced by its emulator and
#      Service Bus replaced by Redis: load, store, verify
#   2. the decisions of lab.sh, with a fake "az" that answers from a file
# The Service Bus adapter is not tested here. lab.sh up tests it against the service.
set -euo pipefail
cd "$(dirname "$0")/../.."
lab=$PWD/infra/azure/lab.sh requests=${1:-2000} rate=${2:-100}
tmp=$(mktemp -d)
net="lab-azure-test"
# The key is public: every emulator has it.
key='C2y6yDjf5/R+ob0N8A7Cgv30VRDJIWEHLM+4QDU5DE2nQ9nDuVTqobD4b8mGGyPMbIZnqyMsEcaGQy67XIw/Jw=='

clean() { docker rm -f lab-azure-{registry,cosmos,redis,api,worker} >/dev/null 2>&1 || true; docker network rm $net >/dev/null 2>&1 || true; }
trap clean EXIT
clean

echo "== decisions, with a fake az"
mkdir "$tmp/bin" "$tmp/answers"
cat >"$tmp/bin/az" <<'FAKE'
#!/usr/bin/env bash
# Answers with the first file whose name is the start of the command.
echo "$*" >>"$FAKE/calls"
case "$*" in
  "account show"*) echo 00000000-0000-0000-0000-000000000000 ;;
  "rest --method get"*) cat "$FAKE/answers/subscription" ;;
  *) for f in "$FAKE"/answers/*; do
      if [[ "$*" == "$(basename "$f")"* ]]; then cat "$f"; [[ $(basename "$f") != *fail ]]; exit; fi
    done ;;
esac
FAKE
chmod +x "$tmp/bin/az"
export FAKE=$tmp
fake() { PATH="$tmp/bin:$PATH" "$lab" "$@"; }
subscription() { echo "{\"displayName\":\"test\",\"subscriptionPolicies\":{\"quotaId\":\"$1\",\"spendingLimit\":\"$2\"}}" >"$tmp/answers/subscription"; }
expect() { # expect <ok|error> <text> <command>
  local want=$1 text=$2 got=ok
  shift 2
  "$@" >"$tmp/said" 2>&1 </dev/null || got=error
  if [[ $got != "$want" ]] || ! grep -q -- "$text" "$tmp/said"; then
    cat "$tmp/said"; echo "expected $want and: $text" >&2; exit 1
  fi
}
subscription PayAsYouGo_2014-09-01 Off
expect error 'can charge you' fake plan
expect error 'can charge you' fake up
expect error 'can charge you' fake load small 10 1
subscription AzureForStudents_2018-01-01 On
expect ok 'spending limit: On' fake plan
expect error 'stopped, nothing was done' env PATH="$tmp/bin:$PATH" bash -c "echo no | '$lab' up"
expect error 'above what a shared Service Bus' fake load big 1000 451
if grep -Eq 'create|register|update|start|delete' "$tmp/calls"; then echo "something would have changed:"; cat "$tmp/calls"; exit 1; fi
expect ok 'clean: nothing' fake check
echo mrl-left >"$tmp/answers/cosmosdb list"
expect error 'databases: mrl-left' fake check
mv "$tmp/answers/cosmosdb list" "$tmp/kept"
echo "no permission" >"$tmp/answers/acr list"
sed -i 's/\*fail \]\]/"acr list" ]]/' "$tmp/bin/az"
expect error 'registries: could not look: no permission' fake check

echo "== images"
docker network create $net >/dev/null
docker run -d --name lab-azure-registry -p 127.0.0.1:5055:5000 registry:2 >/dev/null
fake build
app=$(INSECURE=1 fake push mcr.microsoft.com/azurelinux/distroless/base:3.0 bin/azure/app.tar.gz localhost:5055/app:lab)
generator=$(INSECURE=1 fake push mcr.microsoft.com/azurelinux/base/core:3.0 bin/azure/generator.tar.gz localhost:5055/generator:lab)
echo "$app"; echo "$generator"

echo "== load, with the same programs and the script of the job"
docker run -d --name lab-azure-redis --network $net redis:7-alpine >/dev/null
docker run -d --name lab-azure-cosmos --network $net -p 127.0.0.1:8099:8080 \
  -e ENABLE_TELEMETRY=false -e ENABLE_EXPLORER=false -e GATEWAY_PUBLIC_ENDPOINT=lab-azure-cosmos \
  mcr.microsoft.com/cosmosdb/linux/azure-cosmos-emulator:vnext-preview >/dev/null
for _ in $(seq 60); do curl -sf -m 2 localhost:8099/ready >/dev/null && break; sleep 2; done
CGO_ENABLED=0 go test -c -o "$tmp/store.test" ./internal/store
docker run --rm --network $net -v "$tmp:/t" -e TEST_COSMOS_URL=http://lab-azure-cosmos:8081 -e COSMOS_CREATE=lab \
  "$generator" /t/store.test -test.run TestCosmos
settings=(--network "$net" -e REDIS_ADDR=lab-azure-redis:6379 -e COSMOS_ENDPOINT=http://lab-azure-cosmos:8081 -e "COSMOS_KEY=$key" -e API_TOKEN=test)
docker run -d --name lab-azure-api "${settings[@]}" "$app" /api >/dev/null
docker run -d --name lab-azure-worker "${settings[@]}" -e PARALLEL=4 -e BATCH=25 "$app" /worker >/dev/null
mkdir "$tmp/results"
docker run --rm "${settings[@]}" -v "$tmp/results:/results" -e API_URL=http://lab-azure-api:8080 -e CONNECTIONS=64 \
  -e RUN=azure-emulated -e "REQUESTS=$requests" -e "RATE=$rate" "$generator" /bin/bash /lab/generator.sh >/dev/null
jq -c '{rate: .achieved_rate_per_second, outcomes: .outcomes_per_attempt}' "$tmp/results/azure-emulated/client.json"
jq -c . "$tmp/results/azure-emulated/server.json"
jq -e '.accepted_but_not_stored == 0 and .stored_twice == 0 and .wrong_amount == 0' "$tmp/results/azure-emulated/server.json" >/dev/null
grep -q '"stored_events"' "$tmp/results/azure-emulated/log.txt" # the log survives the end of the container
echo "passed"
