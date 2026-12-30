#!/usr/bin/env bash
# The whole life of the lab on Azure. See README.md in this directory.
#   lab.sh plan                          what would be created, and the subscription. Changes nothing.
#   lab.sh up                            create everything, and test the queue adapter
#   lab.sh contract                      repeat only the test of the queue adapter
#   lab.sh load <name> <requests> <rate> run one test and download the results
#   lab.sh fetch <name>                  download the results again, for example after a lost session
#   lab.sh down                          delete everything, then check
#   lab.sh check                         fail if anything of the lab is left in the subscription
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

LOCATION=${LOCATION:-belgiumcentral}
# Basic or Premium. Premium is one reserved unit, for more than 450 requests per second.
BUS_TIER=${BUS_TIER:-Basic}
project=million-requests-lab
group=${GROUP:-$project}
out=$root/bin/azure
crane_version=v0.20.6
app_base=mcr.microsoft.com/azurelinux/distroless/base:3.0
generator_base=mcr.microsoft.com/azurelinux/base/core:3.0
providers=(Microsoft.App Microsoft.ContainerRegistry Microsoft.DocumentDB Microsoft.ManagedIdentity
  Microsoft.OperationalInsights Microsoft.ServiceBus Microsoft.Storage)

say() { printf '%s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }
need() { for c in "$@"; do command -v "$c" >/dev/null || die "$c is not installed"; done; }

confirm() {
  [[ ${YES:-} == 1 ]] && return
  local answer
  read -r -p "$1 Type yes to go on: " answer
  [[ $answer == yes ]] || die "stopped, nothing was done"
}

need az jq
subscription=$(az account show --query id --output tsv)
suffix=$(printf %s "$subscription" | sha256sum | cut -c1-8)

# A subscription with a spending limit stops when its credit ends. One without it
# sends a bill, so the lab refuses it unless ALLOW_CHARGES=1.
guard() {
  local policies limit
  policies=$(az rest --method get --url "https://management.azure.com/subscriptions/$subscription?api-version=2021-04-01" --output json)
  limit=$(jq -r '.subscriptionPolicies.spendingLimit' <<<"$policies")
  say "Subscription $(jq -r '.displayName + ", offer " + .subscriptionPolicies.quotaId' <<<"$policies"), spending limit: $limit"
  [[ $limit == On || ${ALLOW_CHARGES:-} == 1 ]] ||
    die "this subscription can charge you. Pick another one with: az account set --subscription <id>"
}

plan() {
  local p state
  guard
  say "Region: $LOCATION. Regions that a policy allows:"
  az policy assignment list --query "[].parameters.listOfAllowedLocations.value[]" --output tsv >&2 || say "  could not be read"
  say "Resource providers. The missing ones are registered by up, which is free:"
  for p in "${providers[@]}"; do
    state=$(az provider show --namespace "$p" --query registrationState --output tsv 2>/dev/null) || state=unknown
    say "  $p: $state"
  done
  cat <<TEXT

"up" creates one resource group, $group, with:
  1 container registry (Basic), 1 Service Bus namespace ($BUS_TIER) with 2 queues
  1 Cosmos DB account (serverless) with 1 container of rows
  1 storage account with a file share for the results, 1 managed identity
  1 Container Apps environment with the API (1 to 10 copies), the worker (1 to 5)
  and a job that is the load generator. The API has a public address and requires a token.

Billed while it exists: the registry, by the day, and one idle copy of the API and of the worker.
Billed per use: queue operations, database request units and container time.
TEXT
}

# Cloud Shell has Go and no Docker daemon, so crane builds the images: one layer
# with the programs, on top of a small Microsoft base.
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
  tar -C "$out/app" --owner=0 --group=0 -czf "$out/app.tar.gz" api worker
  tar -C "$out/generator" --owner=0 --group=0 -czf "$out/generator.tar.gz" lab
}

crane() { go run "github.com/google/go-containerregistry/cmd/crane@$crane_version" "$@"; }

# push <base> <layer> <tag>. Prints the image with its digest.
push() {
  crane append --platform linux/amd64 --base "$1" --new_layer "$2" --new_tag "$3" ${INSECURE:+--insecure}
}

output() { az deployment group show --resource-group "$group" --name "$project" --query "properties.outputs.$1.value" --output tsv; }

deploy() {
  az deployment group create --resource-group "$group" --name "$project" --template-file "$here/main.bicep" \
    --parameters suffix="$suffix" location="$LOCATION" minReplicas="${MIN_REPLICAS:-1}" busTier="$BUS_TIER" "$@" --output none
}

up() {
  need go openssl curl tar
  plan
  confirm "This creates resources that use credit or money."
  build
  local p server app generator try
  for p in "${providers[@]}"; do az provider register --namespace "$p" --wait --output none; done
  az group create --name "$group" --location "$LOCATION" --tags "Project=$project" --output none
  say "creating the registry, the queue and the database, several minutes"
  deploy
  server=$(output registryServer)
  az acr login --name "$(output registryName)" --expose-token --query accessToken --output tsv 2>/dev/null |
    crane auth login "$server" --username 00000000-0000-0000-0000-000000000000 --password-stdin
  say "pushing the images"
  app=$(push "$app_base" "$out/app.tar.gz" "$server/app:lab")
  generator=$(push "$generator_base" "$out/generator.tar.gz" "$server/generator:lab")
  say "creating the API, the worker and the generator"
  # A role takes a few minutes to reach every service, so the first pull can fail.
  local token
  token=$(openssl rand -hex 32)
  for try in 1 2 3; do
    if deploy appImage="$app" generatorImage="$generator" apiToken="$token"; then break; fi
    ((try < 3)) || die "the apps were not created. Run: lab.sh down"
    say "trying again in a minute"
    sleep 60
  done
  smoke "$token"
  say "testing the queue adapter against the real service"
  run_job contract 0 0
}

# One event through the real address, with and without the token.
smoke() {
  local url code try
  url=$(output apiUrl)
  local post=(curl -s -o /dev/null -w '%{http_code}' -m 30 -X POST "$url/v1/events" -H 'Content-Type: application/json'
    -d '{"id":"smoke-1","account":"a","amount_cents":1}')
  code=$("${post[@]}") || true
  [[ $code == 401 ]] || die "a call without the token answered $code instead of 401. Run: lab.sh down"
  for try in $(seq 20); do
    code=$("${post[@]}" -H @- <<<"Authorization: Bearer $1") || true
    [[ $code == 202 ]] && break
    say "the API answered $code, its role may not be active yet ($try of 20)"
    sleep 15
  done
  [[ $code == 202 ]] || die "a call with the token answered $code instead of 202. Run: lab.sh down"
  say "ready: 401 without the token, 202 with it"
}

# run_job <run> <requests> <rate>. Waits, and fails if the job does.
run_job() {
  local execution status=Unknown try
  # A new job can take a minute to be visible.
  for try in $(seq 12); do
    az containerapp job show --resource-group "$group" --name mrl-generator --output none 2>/dev/null && break
    sleep 10
  done
  az containerapp job update --resource-group "$group" --name mrl-generator \
    --set-env-vars "RUN=$1" "REQUESTS=$2" "RATE=$3" --output none
  execution=$(az containerapp job start --resource-group "$group" --name mrl-generator --query name --output tsv)
  say "running as $execution. If this session closes, the test goes on: use lab.sh fetch"
  while sleep 10; do
    status=$(az containerapp job execution show --resource-group "$group" --name mrl-generator \
      --job-execution-name "$execution" --query properties.status --output tsv 2>/dev/null) || status=Unknown
    case $status in
      Succeeded) return 0 ;;
      Failed | Stopped | Degraded) break ;;
    esac
  done
  download "$1" && tail -n 40 "$root/results/$1/log.txt" >&2
  die "the job ended as $status"
}

check_load_args() {
  [[ ${1:-} =~ ^[a-z0-9][a-z0-9-]{0,40}$ ]] || die "the name takes lower case letters, digits and hyphens"
  [[ ${2:-} =~ ^[1-9][0-9]*$ && ${3:-} =~ ^[1-9][0-9]*$ ]] || die "requests and rate must be whole numbers"
}

load() {
  check_load_args "$@"
  local requests=$2 rate=$3
  guard
  # A Basic namespace has 1,000 credits per second, and each event takes one to go in
  # and one to come out. Above that the test would measure the throttling.
  ((rate <= 450)) || [[ $(az servicebus namespace show --resource-group "$group" --name "$(output busName)" --query sku.name --output tsv) == Premium ]] ||
    die "$rate/s is above what a Basic Service Bus namespace takes in and out, about 500/s. Create the lab with BUS_TIER=Premium"
  say "$requests requests at $rate/s, about $((requests / rate / 60 + 1)) min."
  # List prices: 3 queue operations at 0.05 USD per million, and about 7 request
  # units per row, reads of the check included, at 0.25 USD per million.
  say "List price: about $(awk -v n="$requests" 'BEGIN{printf "%.3f", n/1e6*(3*0.05+7*0.25)}') USD, plus the registry and container time above the free allowance."
  confirm "This uses credit or money."
  run_job "azure-$1" "$requests" "$rate"
  fetch "$1"
}

download() {
  local key
  key=$(az storage account keys list --resource-group "$group" --account-name "$(output storageName)" --query '[0].value' --output tsv)
  mkdir -p "$root/results/$1"
  AZURE_STORAGE_KEY=$key az storage file download-batch --account-name "$(output storageName)" \
    --source results --pattern "$1/*" --destination "$root/results" --output none --only-show-errors
}

fetch() {
  check_load_args "$1" 1 1
  local dir=$root/results/azure-$1
  download "azure-$1"
  [[ -s $dir/client.json ]] || die "no results for $1 yet"
  metrics "$dir"
  jq -c '{rate: .achieved_rate_per_second, failed: .failed_requests, outcomes: .outcomes_per_attempt, latency: .latency_from_schedule}' "$dir/client.json"
  [[ ! -s $dir/server.json ]] || jq -c . "$dir/server.json"
  [[ ! -s $dir/azure.json ]] || jq -c . "$dir/azure.json"
}

# What only the cloud knows. The metrics can take a few minutes to be complete.
metrics() {
  local dir=$1 from to all='{}' value
  from=$(jq -r '.started_at' "$dir/client.json" | cut -c1-16):00Z
  # Two minutes after the last event was stored, so a later run is not counted here.
  to=$(cat "$dir/client.json" "$dir/server.json" 2>/dev/null | jq -rs '(.[0].started_at | sub("\\..*"; "Z") | fromdate)
    + .[0].seconds + (.[1].drain_seconds // 0) + 120 | floor | todate') || true
  # measure <key> <resource type> <name> <metric> <Total|Count|Maximum> [filter]
  measure() {
    local field=${5,,} filter=()
    [[ -z ${6:-} ]] || filter=(--filter "$6")
    value=$(az monitor metrics list --resource-group "$group" --resource-type "$2" --resource "$3" --metrics "$4" \
      --aggregation "$5" --interval PT1M --start-time "$from" --end-time "$to" "${filter[@]}" --output json |
      jq "[.value[].timeseries[].data[].$field | select(. != null)] | if length == 0 then null elif \"$5\" == \"Maximum\" then max else add end") || value=null
    all=$(jq --arg k "$1" --argjson v "${value:-null}" '.[$k] = $v' <<<"$all")
  }
  local app=Microsoft.App/containerApps bus=Microsoft.ServiceBus/namespaces db=Microsoft.DocumentDB/databaseAccounts
  measure api_requests $app "$project-api" Requests Total
  measure api_replicas_max $app "$project-api" Replicas Maximum
  measure worker_replicas_max $app "$project-worker" Replicas Maximum
  measure queue_messages_in $bus "$(output busName)" IncomingMessages Total
  measure queue_throttled_requests $bus "$(output busName)" ThrottledRequests Total
  measure cosmos_request_units $db "$(output cosmosName)" TotalRequestUnits Total
  measure cosmos_throttled_requests $db "$(output cosmosName)" TotalRequests Count "StatusCode eq '429'"
  value=$(az servicebus queue show --resource-group "$group" --namespace-name "$(output busName)" --name events \
    --query countDetails.deadLetterMessageCount --output tsv) || value=null
  jq --argjson v "${value:-null}" '.dead_letters = $v' <<<"$all" >"$dir/azure.json"
}

down() {
  confirm "This deletes the resource group $group, with every result that was not downloaded."
  if [[ $(az group exists --name "$group") == true ]]; then
    say "deleting, several minutes"
    az group delete --name "$group" --yes || say "the group was not fully deleted. The check below shows what is left."
  fi
  check
}

# Asks each service, and not only for the group. A question that fails counts as
# a problem, because "could not look" is not the same as "nothing there".
check() {
  local bad=0
  look() {
    local what=$1 found
    shift
    if ! found=$("$@" --output tsv 2>&1); then
      say "?  $what: could not look: $found"
      bad=1
    elif [[ -n $found ]]; then
      say "!  $what: $(paste -sd' ' <<<"$found")"
      bad=1
    else
      say "ok $what: none"
    fi
  }
  say "subscription $subscription"
  look "resource groups" az group list --query "[?contains(name, '$project')].name"
  look "tagged resources" az resource list --tag "Project=$project" --query '[].id'
  look registries az acr list --query "[?name=='mrl$suffix'].name"
  look "queue namespaces" az servicebus namespace list --query "[?name=='mrl-$suffix'].name"
  look databases az cosmosdb list --query "[?name=='mrl-$suffix'].name"
  look "storage accounts" az storage account list --query "[?name=='mrl$suffix'].name"
  look "container environments" az containerapp env list --query "[?name=='$project'].name"
  look "container apps" az containerapp list --query "[?starts_with(name, '$project')].name"
  look "container jobs" az containerapp job list --query "[?name=='mrl-generator'].name"
  look identities az identity list --query "[?name=='$project-id'].name"
  if ((bad)); then die "something is left, or could not be checked"; fi
  say "clean: nothing of the lab is left in this subscription"
}

case ${1:-} in
  plan | up | down | check) "$1" ;;
  contract) run_job contract 0 0 ;;
  load) shift; load "$@" ;;
  fetch) [[ -n ${2:-} ]] || die "usage: lab.sh fetch <name>"; fetch "$2" ;;
  build) build ;; # used by test-local.sh
  push) shift; push "$@" ;;
  *) sed -n '2,10p' "$0"; exit 2 ;;
esac
