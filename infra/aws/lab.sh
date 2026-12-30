#!/usr/bin/env bash
# The whole life of the lab on AWS. See README.md in this directory.
#   lab.sh plan                          what would be created, and the account limits. Changes nothing.
#   lab.sh up                            create everything
#   lab.sh load <name> <requests> <rate> run one test and download the results
#   lab.sh fetch <name>                  download the results again, for example after a lost session
#   lab.sh down                          delete everything, then check
#   lab.sh check                         fail if anything of the lab is left in the account
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

export AWS_REGION=${AWS_REGION:-us-east-1} AWS_PAGER=""
export AWS_DEFAULT_REGION=$AWS_REGION
stack=million-requests-lab
# Lambda runs on arm64. The local emulator test sets amd64.
arch=${LAMBDA_ARCH:-arm64}

say() { printf '%s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }
need() { for c in "$@"; do command -v "$c" >/dev/null || die "$c is not installed"; done; }

confirm() {
  [[ ${YES:-} == 1 ]] && return
  local answer
  read -r -p "$1 Type yes to go on: " answer
  [[ $answer == yes ]] || die "stopped, nothing was done"
}

# Version 1 of the command line sends some queue calls to an address of its own,
# whatever endpoint is set.
command -v aws >/dev/null || die "aws is not installed"
[[ $(aws --version 2>&1) == aws-cli/2* ]] || die "version 2 of the AWS command line is required"

account() { aws sts get-caller-identity --query Account --output text; }
bucket() { echo "$stack-$(account)-$AWS_REGION"; }
output() {
  aws cloudformation describe-stacks --stack-name "$stack" \
    --query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue | [0]" --output text
}
concurrency_limit() { aws lambda get-account-settings --query AccountLimit.ConcurrentExecutions --output text; }

plan() {
  local id limit state
  id=$(account)
  limit=$(concurrency_limit)
  state=$(aws freetier get-account-plan-state --region us-east-1 --output json 2>/dev/null) || state="could not be read"
  cat <<TEXT
Account $id, region $AWS_REGION
Plan and credits: $state
Lambda concurrency limit: $limit, so at most $((limit * 10)) requests per second, API and worker together

"up" creates, all named or tagged $stack:
  1 S3 bucket, 2 SQS queues, 1 DynamoDB table (on-demand)
  2 Lambda functions, 1 public function URL that requires a token, 2 log groups
  1 VPC with 1 subnet, and 1 EC2 instance (c7i-flex.large) that terminates itself after 3 hours
  4 IAM roles and profiles

Billed while it exists: the EC2 instance, its public address and its disk.
Billed per use: requests, queue calls and database writes. "load" shows an estimate before each run.
TEXT
}

build() {
  local out=$root/bin/aws
  rm -rf "$out"
  mkdir -p "$out"
  if command -v go >/dev/null; then
    say "building with the local Go"
    (
      cd "$root"
      export CGO_ENABLED=0 GOOS=linux
      GOARCH=$arch go build -trimpath -tags lambda.norpc -ldflags=-s -o "$out/api/bootstrap" ./cmd/aws-api
      GOARCH=$arch go build -trimpath -tags lambda.norpc -ldflags=-s -o "$out/worker/bootstrap" ./cmd/aws-worker
      GOARCH=amd64 go build -trimpath -ldflags=-s -o "$out/" ./cmd/loadgen ./cmd/verify
    )
  else
    need docker
    say "building in Docker"
    docker build --quiet --target aws --build-arg "LAMBDA_ARCH=$arch" --output "$out" "$root" >/dev/null
  fi
  for f in api worker; do (cd "$out/$f" && zip -q -X -j "$out/$f.zip" bootstrap); done
}

up() {
  need zip openssl curl sha256sum
  plan
  confirm "This creates billable resources."
  local b limit api=0 worker=100 out=$root/bin/aws
  b=$(bucket)
  limit=$(concurrency_limit)
  # 100 units must stay unreserved. New accounts start below that, and then
  # nothing can be reserved.
  if ((limit >= 1000)); then api=600; else worker=2; fi

  build
  if ! aws s3api head-bucket --bucket "$b" >/dev/null 2>&1; then
    say "creating bucket $b"
    aws s3 mb "s3://$b" >/dev/null
  fi
  aws s3api put-bucket-tagging --bucket "$b" --tagging "TagSet=[{Key=Project,Value=$stack}]"
  # The key changes with the content, so CloudFormation sees every new build.
  local api_key worker_key
  api_key=lambda/api-$(sha256sum "$out/api.zip" | cut -c1-16).zip
  worker_key=lambda/worker-$(sha256sum "$out/worker.zip" | cut -c1-16).zip
  aws s3 cp --quiet "$out/api.zip" "s3://$b/$api_key"
  aws s3 cp --quiet "$out/worker.zip" "s3://$b/$worker_key"
  for f in "$out/loadgen" "$out/verify" "$here/generator.sh"; do aws s3 cp --quiet "$f" "s3://$b/bin/$(basename "$f")"; done

  say "creating the stack, a few minutes"
  aws cloudformation deploy --stack-name "$stack" --template-file "$here/template.yaml" \
    --capabilities CAPABILITY_IAM --no-fail-on-empty-changeset --tags "Project=$stack" \
    --parameter-overrides "CodeBucket=$b" "ApiCode=$api_key" "WorkerCode=$worker_key" \
    "ApiToken=$(openssl rand -hex 32)" "ApiConcurrency=$api" "WorkerConcurrency=$worker" \
    "Architecture=${arch/amd64/x86_64}" \
    "AlertEmail=${ALERT_EMAIL:-}" >&2
  smoke
}

# One event through the real URL, with and without the token.
smoke() {
  local url token code
  url=$(output ApiUrl)
  token=$(aws lambda get-function-configuration --function-name "$(output ApiFunction)" --query Environment.Variables.API_TOKEN --output text)
  local post=(curl -s -o /dev/null -w '%{http_code}' -X POST "${url%/}/v1/events" -H 'Content-Type: application/json'
    -d '{"id":"smoke-1","account":"a","amount_cents":1}')
  code=$("${post[@]}")
  [[ $code == 401 ]] || die "a call without the token answered $code instead of 401. Run: lab.sh down"
  code=$("${post[@]}" -H @- <<<"Authorization: Bearer $token")
  [[ $code == 202 ]] || die "a call with the token answered $code instead of 202. Run: lab.sh down"
  say "ready: 401 without the token, 202 with it"
}

check_load_args() {
  [[ ${1:-} =~ ^[a-z0-9][a-z0-9-]{0,40}$ ]] || die "the name takes lower case letters, digits and hyphens"
  [[ ${2:-} =~ ^[1-9][0-9]*$ && ${3:-} =~ ^[1-9][0-9]*$ ]] || die "requests and rate must be whole numbers"
}

load() {
  need jq
  check_load_args "$@"
  local name=$1 requests=$2 rate=$3 limit id b command status seconds
  limit=$(concurrency_limit)
  # The queue adds one worker call per 10 events. Above the limit Lambda answers
  # 429, and the test would measure the quota instead of the service.
  if ((rate * 11 / 10 > limit * 10)); then
    die "$rate/s needs a Lambda concurrency limit of $((rate * 11 / 100 + 1)) or more, and this account has $limit"
  fi
  ((rate <= 4000)) || say "note: a new on-demand table takes 4,000 writes per second. Above that the queue grows first."
  id=$(output GeneratorId)
  b=$(bucket)
  seconds=$((requests / rate))
  # List prices in us-east-1, per request: 1.1 Lambda calls and their time, 1.2 queue calls and 1 write.
  say "$requests requests at $rate/s, about $((seconds / 60 + 1)) min."
  say "List price without any free allowance: about $(awk -v n="$requests" 'BEGIN{printf "%.2f", n/1e6*(1.1*0.20+0.20+1.2*0.40+0.625)}') USD, plus the instance."
  confirm "This spends credits or money."

  command=$(aws ssm send-command --instance-ids "$id" --document-name AWS-RunShellScript --comment "$stack $name" \
    --timeout-seconds 600 --query Command.CommandId --output text --parameters "$(
      jq -n --arg b "$b" --arg run "bash /opt/lab/generator.sh $name $requests $rate" --arg t "$((seconds + 1800))" \
        '{commands: ["set -e", "aws s3 cp --quiet s3://\($b)/bin/generator.sh /opt/lab/generator.sh", $run], executionTimeout: [$t]}'
    )")
  say "running. If this session closes, the test goes on: use lab.sh fetch $name"
  while sleep 10; do
    status=$(aws ssm get-command-invocation --command-id "$command" --instance-id "$id" --query Status --output text 2>/dev/null) || status=Pending
    case $status in
      Pending | InProgress | Delayed) ;;
      *) break ;;
    esac
  done
  (fetch "$name") || true # in a subshell, so that its exit does not hide the reason below
  if [[ $status != Success ]]; then
    aws ssm get-command-invocation --command-id "$command" --instance-id "$id" --query StandardErrorContent --output text >&2
    die "the run ended as $status"
  fi
}

fetch() {
  need jq
  check_load_args "$1" 1 1
  local dir=$root/results/aws-$1
  mkdir -p "$dir"
  aws s3 cp --quiet --recursive "s3://$(bucket)/results/$1" "$dir"
  [[ -s $dir/client.json ]] || die "no results for $1 yet"
  metrics "$dir"
  jq -c '{rate: .achieved_rate_per_second, failed: .failed_requests, outcomes: .outcomes_per_attempt, latency: .latency_from_schedule}' "$dir/client.json"
  [[ ! -s $dir/server.json ]] || jq -c . "$dir/server.json"
  [[ ! -s $dir/aws.json ]] || jq -c . "$dir/aws.json"
}

# What only the cloud knows. CloudWatch can take a few minutes to be complete.
metrics() {
  local dir=$1 from to f out='{}' value
  from=$(jq -r '.started_at' "$dir/client.json" | cut -c1-19)
  # Two minutes after the last event was stored, so a later run is not counted here.
  to=$(cat "$dir/client.json" "$dir/server.json" 2>/dev/null | jq -rs '(.[0].started_at | sub("\\..*"; "Z") | fromdate)
    + .[0].seconds + (.[1].drain_seconds // 0) + 120 | floor | todate | rtrimstr("Z")') || true
  for f in api worker; do
    local fn=$stack-$f
    for m in Invocations:Sum Throttles:Sum Errors:Sum ConcurrentExecutions:Maximum; do
      value=$(aws cloudwatch get-metric-statistics --namespace AWS/Lambda --metric-name "${m%:*}" --statistics "${m#*:}" \
        --dimensions "Name=FunctionName,Value=$fn" --start-time "${from}Z" --end-time "${to}Z" --period 60 --output json |
        jq "[.Datapoints[].${m#*:}] | if length == 0 then null elif \"${m#*:}\" == \"Sum\" then add else max end") || value=null
      out=$(jq --arg f "$f" --arg k "${m%:*}" --argjson v "$value" '.[$f][$k] = $v' <<<"$out")
    done
    value=$(aws logs filter-log-events --log-group-name "/aws/lambda/$fn" --start-time "$(($(date -ud "${from}Z" +%s) * 1000))" --end-time "$(($(date -ud "${to}Z" +%s) * 1000))" \
      --filter-pattern '"cold start"' --query 'events[].message' --output json |
      jq '[.[] | select(contains("cold start"))] | length') || value=null
    out=$(jq --arg f "$f" --argjson v "$value" '.[$f].ColdStarts = $v' <<<"$out")
  done
  value=$(aws sqs get-queue-attributes --queue-url "$(output DeadLetters)" --attribute-names ApproximateNumberOfMessages \
    --query Attributes.ApproximateNumberOfMessages --output text) || value=null
  jq --argjson v "$value" '.dead_letters = $v' <<<"$out" >"$dir/aws.json"
}

down() {
  local b
  b=$(bucket)
  confirm "This deletes the stack, the bucket and every result that was not downloaded."
  say "deleting the stack, a few minutes"
  aws cloudformation delete-stack --stack-name "$stack"
  aws cloudformation wait stack-delete-complete --stack-name "$stack" ||
    say "the stack was not fully deleted. The check below shows what is left."
  if aws s3api head-bucket --bucket "$b" >/dev/null 2>&1; then aws s3 rb --force "s3://$b" >/dev/null; fi
  check
}

# Asks each service, and not only CloudFormation. A question that fails counts
# as a problem, because "could not look" is not the same as "nothing there".
check() {
  local bad=0 b
  b=$(bucket)
  look() {
    local what=$1 found
    shift
    if ! found=$("$@" --output text 2>&1); then
      say "?  $what: could not look: $found"
      bad=1
      return
    fi
    found=$(tr '\t' '\n' <<<"$found" | grep -vx None | sort -u | paste -sd' ' || true) # None is an empty page
    if [[ -n $found ]]; then
      say "!  $what: $found"
      bad=1
    else
      say "ok $what: none"
    fi
  }
  look stack aws cloudformation list-stacks --query "StackSummaries[?StackName=='$stack' && StackStatus!='DELETE_COMPLETE'].[StackName,StackStatus]"
  look bucket aws s3api list-buckets --query "Buckets[?Name=='$b'].Name"
  look functions aws lambda list-functions --query "Functions[?starts_with(FunctionName,'$stack')].FunctionName"
  look queues aws sqs list-queues --queue-name-prefix "$stack" --query QueueUrls
  look tables aws dynamodb list-tables --query "TableNames[?starts_with(@,'$stack')]"
  look "log groups" aws logs describe-log-groups --log-group-name-prefix "/aws/lambda/$stack" --query 'logGroups[].logGroupName'
  look instances aws ec2 describe-instances --filters "Name=tag:Project,Values=$stack" \
    Name=instance-state-name,Values=pending,running,stopping,stopped --query 'Reservations[].Instances[].InstanceId'
  look disks aws ec2 describe-volumes --filters "Name=tag:Project,Values=$stack" --query 'Volumes[].VolumeId'
  look networks aws ec2 describe-vpcs --filters "Name=tag:Project,Values=$stack" --query 'Vpcs[].VpcId'
  look roles aws iam list-roles --query "Roles[?starts_with(RoleName,'$stack')].RoleName"
  look "instance profiles" aws iam list-instance-profiles --query "InstanceProfiles[?starts_with(InstanceProfileName,'$stack')].InstanceProfileName"
  if ((bad)); then die "something is left, or could not be checked"; fi
  say "clean: nothing of the lab is left in this account and region"
}

case ${1:-} in
  plan | up | down | check) "$1" ;;
  load) shift; load "$@" ;;
  fetch) [[ -n ${2:-} ]] || die "usage: lab.sh fetch <name>"; fetch "$2" ;;
  *) sed -n '2,9p' "$0"; exit 2 ;;
esac
