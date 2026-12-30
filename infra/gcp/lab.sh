#!/usr/bin/env bash
# The whole life of the lab on Google Cloud. See README.md in this directory.
#   lab.sh plan                          what would be created, and the billing accounts. Changes nothing.
#   lab.sh up                            create a project with everything in it, and test the queue adapter
#   lab.sh contract                      repeat only the test of the queue adapter
#   lab.sh load <name> <requests> <rate> run one test and download the results
#   lab.sh workers <copies>              change the number of copies of the worker
#   lab.sh update                        build again and replace the programs, keeping the data
#   lab.sh fetch <name>                  download the results again, for example after a lost session
#   lab.sh down                          delete the project, then check
#   lab.sh check                         fail if an active project of the lab is left
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

LOCATION=${LOCATION:-us-east1}
lab=million-requests-lab
out=$root/bin/gcp
crane_version=v0.20.6
app_base=gcr.io/distroless/static-debian12:latest
generator_base=mcr.microsoft.com/azurelinux/base/core:3.0
apis=(run.googleapis.com pubsub.googleapis.com firestore.googleapis.com artifactregistry.googleapis.com
  storage.googleapis.com iam.googleapis.com monitoring.googleapis.com)
export CLOUDSDK_CORE_DISABLE_PROMPTS=1

say() { printf '%s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }
need() { for c in "$@"; do command -v "$c" >/dev/null || die "$c is not installed"; done; }

confirm() {
  [[ ${YES:-} == 1 ]] && return
  local answer
  read -r -p "$1 Type yes to go on: " answer
  [[ $answer == yes ]] || die "stopped, nothing was done"
}

need gcloud jq

# The lab has a project of its own, found by its label. The project that is set in
# gcloud is never used, so nothing else can be touched by mistake.
# The list lags behind a deletion, so each project is asked for its state.
projects() {
  local p all
  all=$(gcloud projects list --filter="labels.lab=$lab AND lifecycleState=ACTIVE" --format='value(projectId)') || return 1
  for p in $all; do
    [[ $(gcloud projects describe "$p" --format='value(lifecycleState)') != ACTIVE ]] || echo "$p"
  done
}
project() {
  local found
  found=$(projects)
  [[ $(wc -w <<<"$found") == 1 ]] || die "expected one active project of the lab, found: ${found:-none}"
  echo "$found"
}

plan() {
  say "Billing accounts that this user can see:"
  gcloud billing accounts list --format='table[box=false](name.basename():label=ID, displayName, open)' >&2
  cat <<TEXT

The command line does not say if a billing account is a free trial. Look at the
Billing page in the console first: a trial stops when its credit ends, and a paid
account sends a bill.

"up" creates one project, linked to BILLING_ACCOUNT, in $LOCATION, with:
  1 image repository, 1 storage bucket for the results, 1 service account
  3 Pub/Sub topics with 3 subscriptions, 1 Firestore database
  1 Cloud Run service, the API (1 to 10 copies). It is public and requires a token
  1 Cloud Run worker pool, the worker (1 copy), and 1 job, the load generator

Billed while it exists, above the free allowance: one copy of the API and the worker.
Billed per use: messages, database writes and reads, container time.
TEXT
}

# Cloud Shell has Go. crane builds each image without Docker: one layer with the
# programs, on top of a small base.
build() {
  need go tar
  say "building"
  mkdir -p "$out/app" "$out/generator/lab"
  (
    cd "$root"
    export CGO_ENABLED=0 GOOS=linux GOARCH=amd64
    go build -trimpath -ldflags=-s -o "$out/app/" ./cmd/api ./cmd/worker
    go build -trimpath -ldflags=-s -o "$out/generator/lab/" ./cmd/loadgen ./cmd/verify
    go test -c -trimpath -o "$out/generator/lab/queue.test" ./internal/queue
  )
  cp "$here/generator.sh" "$out/generator/lab/"
  # The base of the generator does not trust the certificates of Google. The base of
  # the API does, so both use the same list.
  crane export --platform linux/amd64 "$app_base" - | tar -xO --wildcards '*etc/ssl/certs/ca-certificates.crt' >"$out/generator/lab/ca.crt"
  [[ $(grep -c BEGIN "$out/generator/lab/ca.crt") -gt 100 ]] || die "the list of certificates is incomplete"
  tar -C "$out/app" --owner=0 --group=0 -czf "$out/app.tar.gz" api worker
  tar -C "$out/generator" --owner=0 --group=0 -czf "$out/generator.tar.gz" lab
}

crane() { go run "github.com/google/go-containerregistry/cmd/crane@$crane_version" "$@"; }

# push <base> <layer> <tag>. Prints the image with its digest.
push() {
  crane append --platform linux/amd64 --base "$1" --new_layer "$2" --new_tag "$3" ${INSECURE:+--insecure}
}

# Permissions of a new project take a minute or two to reach every service.
again() {
  local try
  for try in $(seq 12); do
    "$@" && return
    ((try < 12)) || return 1
    say "trying again in 20 seconds"
    sleep 20
  done
}

up() {
  need go openssl curl tar
  plan
  [[ -n ${BILLING_ACCOUNT:-} ]] || die "set BILLING_ACCOUNT to the ID of the account that pays"
  [[ -z $(projects) ]] || die "an active project of the lab exists: $(projects). Run: lab.sh down"
  confirm "This creates resources that use credit or money."
  build
  local p number app generator token sa repo env role
  p=mrl-$(openssl rand -hex 5)
  say "creating project $p"
  gcloud projects create "$p" --name="$lab" --labels="lab=$lab"
  gcloud billing projects link "$p" --billing-account="$BILLING_ACCOUNT" --format=none
  gcloud services enable "${apis[@]}" --project="$p"
  number=$(gcloud projects describe "$p" --format='value(projectNumber)')

  say "creating the queue, the database and the identity"
  sa=lab-app@$p.iam.gserviceaccount.com
  again gcloud iam service-accounts create lab-app --project="$p"
  for role in pubsub.publisher pubsub.subscriber datastore.user; do
    again gcloud projects add-iam-policy-binding "$p" --member="serviceAccount:$sa" --role="roles/$role" --condition=None --format=none
  done
  # A project that is minutes old can refuse every region until its policy is ready.
  for role in events contract dead; do again gcloud pubsub topics create "$role" --project="$p"; done
  gcloud pubsub subscriptions create dead --topic=dead --project="$p"
  gcloud pubsub subscriptions create contract --topic=contract --ack-deadline=10 --project="$p"
  gcloud pubsub subscriptions create events --topic=events --ack-deadline=60 --dead-letter-topic=dead --max-delivery-attempts=10 --project="$p"
  # Pub/Sub itself moves a message to the dead letters, so it needs both rights.
  role=serviceAccount:service-$number@gcp-sa-pubsub.iam.gserviceaccount.com
  again gcloud pubsub topics add-iam-policy-binding dead --member="$role" --role=roles/pubsub.publisher --project="$p" --format=none
  again gcloud pubsub subscriptions add-iam-policy-binding events --member="$role" --role=roles/pubsub.subscriber --project="$p" --format=none
  again gcloud firestore databases create --location="$LOCATION" --project="$p" --format=none
  # Only the name of each document is indexed, as in the other databases of the lab.
  for role in account amount_cents accepted_us stored_us; do
    gcloud firestore indexes fields update "$role" --collection-group=events --disable-indexes --async --project="$p" --format=none
  done
  gcloud storage buckets create "gs://$p-results" --location="$LOCATION" --uniform-bucket-level-access --public-access-prevention --project="$p"
  gcloud storage buckets add-iam-policy-binding "gs://$p-results" --member="serviceAccount:$sa" --role=roles/storage.objectUser --format=none
  gcloud artifacts repositories create lab --repository-format=docker --location="$LOCATION" --project="$p"

  say "pushing the images"
  repo=$LOCATION-docker.pkg.dev/$p/lab
  gcloud auth print-access-token | crane auth login "$LOCATION-docker.pkg.dev" --username oauth2accesstoken --password-stdin
  app=$(again push "$app_base" "$out/app.tar.gz" "$repo/app:lab")
  generator=$(push "$generator_base" "$out/generator.tar.gz" "$repo/generator:lab")

  say "creating the API, the worker and the generator"
  token=$(openssl rand -hex 32)
  env=PUBSUB_PROJECT=$p,FIRESTORE_PROJECT=$p
  # The API answers calls from outside with its own token, so Cloud Run does not
  # ask for a Google identity too.
  again gcloud run deploy api --image="$app" --command=/api --region="$LOCATION" --project="$p" --service-account="$sa" \
    --no-invoker-iam-check --cpu=1 --memory=512Mi --concurrency=50 --min="${MIN_REPLICAS:-1}" --max=10 \
    --set-env-vars="$env,API_TOKEN=$token"
  again gcloud run worker-pools deploy worker --image="$app" --command=/worker --region="$LOCATION" --project="$p" \
    --service-account="$sa" --cpu=1 --memory=512Mi --instances="${WORKERS:-1}" --set-env-vars="$env,PARALLEL=4,BATCH=25"
  again gcloud run jobs deploy generator --image="$generator" --command=/bin/bash --args=/lab/generator.sh --region="$LOCATION" \
    --project="$p" --service-account="$sa" --cpu=2 --memory=4Gi --task-timeout=3h --max-retries=0 \
    --add-volume="name=results,type=cloud-storage,bucket=$p-results" --add-volume-mount=volume=results,mount-path=/results \
    --set-env-vars="$env,API_TOKEN=$token,RESULTS=/results,API_URL=$(url "$p")"
  smoke "$p" "$token"
  contract
}

url() { gcloud run services describe api --region="$LOCATION" --project="$1" --format='value(status.url)'; }

# One event through the real address, with and without the token.
smoke() {
  local code try
  local post=(curl -s -o /dev/null -w '%{http_code}' -m 30 -X POST "$(url "$1")/v1/events" -H 'Content-Type: application/json'
    -d '{"id":"smoke-1","account":"a","amount_cents":1}')
  code=$("${post[@]}") || true
  [[ $code == 401 ]] || die "a call without the token answered $code instead of 401. Run: lab.sh down"
  for try in $(seq 20); do
    code=$("${post[@]}" -H @- <<<"Authorization: Bearer $2") || true
    [[ $code == 202 ]] && break
    say "the API answered $code, its role may not be active yet ($try of 20)"
    sleep 15
  done
  [[ $code == 202 ]] || die "a call with the token answered $code instead of 202. Run: lab.sh down"
  say "ready: 401 without the token, 202 with it"
}

# A worker pool has a fixed size. It does not grow with the queue by itself.
workers() {
  [[ ${1:-} =~ ^[1-9][0-9]?$ ]] || die "usage: lab.sh workers <copies>, from 1 to 99"
  gcloud run worker-pools update worker --instances="$1" --region="$LOCATION" --project="$(project)"
}

update() {
  local p repo app image
  p=$(project)
  repo=$LOCATION-docker.pkg.dev/$p/lab
  build
  gcloud auth print-access-token | crane auth login "$LOCATION-docker.pkg.dev" --username oauth2accesstoken --password-stdin
  app=$(push "$app_base" "$out/app.tar.gz" "$repo/app:lab")
  image=$(push "$generator_base" "$out/generator.tar.gz" "$repo/generator:lab")
  gcloud run services update api --image="$app" --region="$LOCATION" --project="$p"
  gcloud run worker-pools update worker --image="$app" --region="$LOCATION" --project="$p"
  gcloud run jobs update generator --image="$image" --region="$LOCATION" --project="$p"
}

contract() {
  say "testing the queue adapter against the real service"
  run_job contract 0 0
  download contract
  # A test that was skipped also ends well, so the log has to say that it passed.
  grep -- '--- PASS: TestPubSubContract' "$root/results/contract/log.txt" >&2 || die "the log does not show the test passing"
}

# run_job <run> <requests> <rate>. Waits, and fails if the job does.
run_job() {
  local p
  p=$(project)
  say "running. If this session closes, the test goes on: use lab.sh fetch"
  gcloud run jobs execute generator --region="$LOCATION" --project="$p" --wait --format=none \
    --update-env-vars="RUN=$1,REQUESTS=$2,RATE=$3" && return
  download "$1" && tail -n 40 "$root/results/$1/log.txt" >&2
  die "the job failed"
}

check_load_args() {
  [[ ${1:-} =~ ^[a-z0-9][a-z0-9-]{0,40}$ ]] || die "the name takes lower case letters, digits and hyphens"
  [[ ${2:-} =~ ^[1-9][0-9]*$ && ${3:-} =~ ^[1-9][0-9]*$ ]] || die "requests and rate must be whole numbers"
}

load() {
  check_load_args "$@"
  local requests=$2 rate=$3
  # A new Firestore collection takes 500 writes per second and grows by half every
  # five minutes. Above that the test would measure the growth.
  ((rate <= 500)) || say "note: a new Firestore collection starts at 500 writes per second. Above that the queue grows first."
  say "$requests requests at $rate/s, about $((requests / rate / 60 + 1)) min."
  # List prices: a write at 0.09 USD and a read by verify at 0.03 USD per 100,000.
  say "List price: about $(awk -v n="$requests" 'BEGIN{printf "%.3f", n/1e5*0.12}') USD for the database, before the free daily amount. Container time is extra."
  confirm "This uses credit or money."
  run_job "gcp-$1" "$requests" "$rate"
  fetch "$1"
}

download() {
  mkdir -p "$root/results/$1"
  gcloud storage cp --recursive "gs://$(project)-results/$1/*" "$root/results/$1/" --quiet 2>/dev/null
}

fetch() {
  check_load_args "$1" 1 1
  local dir=$root/results/gcp-$1
  download "gcp-$1"
  [[ -s $dir/client.json ]] || die "no results for $1 yet"
  metrics "$dir"
  jq -c '{rate: .achieved_rate_per_second, failed: .failed_requests, outcomes: .outcomes_per_attempt, latency: .latency_from_schedule}' "$dir/client.json"
  [[ ! -s $dir/server.json ]] || jq -c . "$dir/server.json"
  jq -c . "$dir/gcp.json"
}

# What only the cloud knows. The metrics can take a few minutes to be complete.
metrics() {
  local dir=$1 p from to token all='{}' value
  p=$(project)
  token=$(gcloud auth print-access-token)
  from=$(jq -r '.started_at' "$dir/client.json" | cut -c1-16):00Z
  # Two minutes after the last event was stored, so a later run is not counted here.
  to=$(cat "$dir/client.json" "$dir/server.json" 2>/dev/null | jq -rs '(.[0].started_at | sub("\\..*"; "Z") | fromdate)
    + .[0].seconds + (.[1].drain_seconds // 0) + 120 | floor | todate') || true
  # measure <key> <metric type> <ALIGN_SUM|ALIGN_MAX>
  measure() {
    value=$(curl -sf -m 30 -G "https://monitoring.googleapis.com/v3/projects/$p/timeSeries" -H @- <<<"Authorization: Bearer $token" \
      --data-urlencode "filter=metric.type=\"$2\"" --data-urlencode "interval.startTime=$from" --data-urlencode "interval.endTime=$to" \
      --data-urlencode "aggregation.alignmentPeriod=60s" --data-urlencode "aggregation.perSeriesAligner=$3" |
      jq "[.timeSeries[]?.points[].value | (.int64Value // .doubleValue // empty) | tonumber] | if length == 0 then null elif \"$3\" == \"ALIGN_MAX\" then max else add end") || value=null
    all=$(jq --arg k "$1" --argjson v "${value:-null}" '.[$k] = $v' <<<"$all")
  }
  measure api_requests run.googleapis.com/request_count ALIGN_SUM
  measure api_copies_max run.googleapis.com/container/instance_count ALIGN_MAX
  measure queue_messages_in pubsub.googleapis.com/topic/send_message_operation_count ALIGN_SUM
  measure dead_letters pubsub.googleapis.com/subscription/dead_letter_message_count ALIGN_SUM
  measure database_writes firestore.googleapis.com/document/write_count ALIGN_SUM
  measure database_reads firestore.googleapis.com/document/read_count ALIGN_SUM
  jq . <<<"$all" >"$dir/gcp.json"
}

down() {
  local p
  confirm "This deletes the project of the lab, with every result that was not downloaded."
  for p in $(projects); do
    say "deleting project $p"
    # Google advises to take the billing account off first, so nothing can be charged later.
    gcloud billing projects unlink "$p" --format=none
    gcloud projects delete "$p"
  done
  check
}

# Everything is in the project, and a deleted project stops working at once. Google
# keeps it for 30 days in case the owner wants it back, with no billing account.
check() {
  local found deleted
  found=$(projects) || die "could not look"
  [[ -z $found ]] || die "still active: $found"
  deleted=$(gcloud projects list --filter="labels.lab=$lab AND lifecycleState=DELETE_REQUESTED" --format='value(projectId)') || die "could not look"
  say "clean: no active project of the lab"
  [[ -z $deleted ]] || say "being deleted, stopped and without a billing account: $(paste -sd' ' <<<"$deleted")"
}

case ${1:-} in
  plan | up | down | check | contract | update) "$1" ;;
  workers) workers "${2:-}" ;;
  load) shift; load "$@" ;;
  fetch) [[ -n ${2:-} ]] || die "usage: lab.sh fetch <name>"; fetch "$2" ;;
  build) build ;; # used by test-local.sh
  push) shift; push "$@" ;;
  *) sed -n '2,11p' "$0"; exit 2 ;;
esac
