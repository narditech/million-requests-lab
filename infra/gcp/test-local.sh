#!/usr/bin/env bash
# What can be tested without a Google Cloud account, on this machine:
#   1. the queue and store adapters, against the emulators that Google publishes
#   2. the real images, built by lab.sh, end to end against the same emulators
#   3. the decisions of lab.sh, with a fake "gcloud" that answers from a file
set -euo pipefail
cd "$(dirname "$0")/../.."
lab=$PWD/infra/gcp/lab.sh requests=${1:-2000} rate=${2:-100}
tmp=$(mktemp -d)
net="lab-gcp-test"
emulators=gcr.io/google.com/cloudsdktool/google-cloud-cli:emulators

clean() { docker rm -f lab-gcp-{registry,pubsub,firestore,api,worker} >/dev/null 2>&1 || true; docker network rm $net >/dev/null 2>&1 || true; }
trap clean EXIT
clean

echo "== decisions, with a fake gcloud"
mkdir "$tmp/bin"
cat >"$tmp/bin/gcloud" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE/calls"
case "$*" in
  "projects list"*DELETE_REQUESTED*) ;;
  "projects describe"*) echo ACTIVE ;;
  "projects list"*) [[ ! -e $FAKE/broken ]] || exit 1; cat "$FAKE/active" 2>/dev/null || true ;;
esac
FAKE
chmod +x "$tmp/bin/gcloud"
export FAKE=$tmp
fake() { PATH="$tmp/bin:$PATH" "$lab" "$@"; }
expect() { # expect <ok|error> <text> <command>
  local want=$1 text=$2 got=ok
  shift 2
  "$@" >"$tmp/said" 2>&1 </dev/null || got=error
  if [[ $got != "$want" ]] || ! grep -q -- "$text" "$tmp/said"; then
    cat "$tmp/said"; echo "expected $want and: $text" >&2; exit 1
  fi
}
expect ok 'does not say if a billing account is a free trial' fake plan
expect error 'set BILLING_ACCOUNT' fake up
expect error 'stopped, nothing was done' env BILLING_ACCOUNT=x PATH="$tmp/bin:$PATH" bash -c "echo no | '$lab' up"
expect ok 'clean: no active project' fake check
expect error 'expected one active project of the lab, found: none' env YES=1 PATH="$tmp/bin:$PATH" "$lab" load small 10 1
echo mrl-left >"$tmp/active"
expect error 'still active: mrl-left' fake check
expect error 'an active project of the lab exists' env BILLING_ACCOUNT=x PATH="$tmp/bin:$PATH" "$lab" up
touch "$tmp/broken"
expect error 'could not look' fake check
if grep -Eq 'create|deploy|execute|enable|link|update|delete' "$tmp/calls"; then echo "something would have changed:"; cat "$tmp/calls"; exit 1; fi

echo "== images"
docker network create $net >/dev/null
docker run -d --name lab-gcp-registry -p 127.0.0.1:5056:5000 registry:2 >/dev/null
fake build
app=$(INSECURE=1 fake push gcr.io/distroless/static-debian12:latest bin/gcp/app.tar.gz localhost:5056/app:lab)
generator=$(INSECURE=1 fake push mcr.microsoft.com/azurelinux/base/core:3.0 bin/gcp/generator.tar.gz localhost:5056/generator:lab)
echo "$app"; echo "$generator"

echo "== adapters, against the emulators"
docker run -d --name lab-gcp-pubsub --network $net $emulators gcloud beta emulators pubsub start --host-port=0.0.0.0:8085 --project=lab-test >/dev/null
docker run -d --name lab-gcp-firestore --network $net $emulators gcloud emulators firestore start --host-port=0.0.0.0:8086 >/dev/null
for _ in $(seq 60); do
  [[ $(docker logs lab-gcp-pubsub 2>&1) == *'listening on'* && $(docker logs lab-gcp-firestore 2>&1) == *'is now running'* ]] && break
  sleep 2
done
settings=(--network "$net" -e PUBSUB_EMULATOR_HOST=lab-gcp-pubsub:8085 -e FIRESTORE_EMULATOR_HOST=lab-gcp-firestore:8086
  -e PUBSUB_PROJECT=lab-test -e FIRESTORE_PROJECT=lab-test -e API_TOKEN=test)
CGO_ENABLED=0 go test -c -o "$tmp/store.test" ./internal/store
mkdir -m 777 "$tmp/results"
docker run --rm "${settings[@]}" -v "$tmp:/t" "$generator" /t/store.test -test.v -test.run '^TestFirestoreContract$' | grep -- '--- PASS: TestFirestoreContract '
docker run --rm "${settings[@]}" -v "$tmp/results:/results" -e RESULTS=/results -e RUN=contract "$generator" /bin/bash /lab/generator.sh >/dev/null
grep -- '--- PASS: TestPubSubContract' "$tmp/results/contract/log.txt"

echo "== load, with the same programs and the script of the job"
docker run --rm --network $net $emulators bash -c '
  api=http://lab-gcp-pubsub:8085/v1/projects/lab-test
  curl -sf --noproxy lab-gcp-pubsub -X PUT $api/topics/events >/dev/null
  curl -sf --noproxy lab-gcp-pubsub -X PUT -H "Content-Type: application/json" -d "{\"topic\":\"projects/lab-test/topics/events\",\"ackDeadlineSeconds\":60}" $api/subscriptions/events >/dev/null'
docker run -d --name lab-gcp-api "${settings[@]}" "$app" /api >/dev/null
docker run -d --name lab-gcp-worker "${settings[@]}" -e PARALLEL=4 -e BATCH=25 "$app" /worker >/dev/null
docker run --rm "${settings[@]}" -v "$tmp/results:/results" -e RESULTS=/results -e API_URL=http://lab-gcp-api:8080 -e CONNECTIONS=64 \
  -e RUN=gcp-emulated -e "REQUESTS=$requests" -e "RATE=$rate" "$generator" /bin/bash /lab/generator.sh >/dev/null
jq -c '{rate: .achieved_rate_per_second, outcomes: .outcomes_per_attempt}' "$tmp/results/gcp-emulated/client.json"
jq -c . "$tmp/results/gcp-emulated/server.json"
jq -e '.accepted_but_not_stored == 0 and .stored_twice == 0 and .wrong_amount == 0' "$tmp/results/gcp-emulated/server.json" >/dev/null
grep -q '"stored_events"' "$tmp/results/gcp-emulated/log.txt"
echo "passed"
