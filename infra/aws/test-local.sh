#!/usr/bin/env bash
# Runs the whole AWS lab against LocalStack, an emulator on this machine:
# create, load, verify, delete, and check that the check notices leftovers.
# It cannot reach AWS: the endpoint is local, the keys are fake, and every HTTPS
# call to another host goes to a proxy that does not exist.
set -euo pipefail
cd "$(dirname "$0")/../.."
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
export AWS_REGION=us-east-1 YES=1 LAMBDA_ARCH=${LAMBDA_ARCH:-amd64}
export HTTPS_PROXY=http://127.0.0.1:9 https_proxy=http://127.0.0.1:9
export NO_PROXY=localhost,127.0.0.1,.localstack.cloud no_proxy=localhost,127.0.0.1,.localstack.cloud
unset AWS_PROFILE AWS_SESSION_TOKEN
lab=infra/aws/lab.sh requests=${1:-300} rate=${2:-10}

docker rm -f lab-localstack >/dev/null 2>&1 || true
docker run -d --name lab-localstack -p 127.0.0.1:4566:4566 -v /var/run/docker.sock:/var/run/docker.sock \
  localstack/localstack:4.9 >/dev/null
trap 'docker rm -f lab-localstack >/dev/null 2>&1' EXIT
until curl -sf -m 2 localhost:4566/_localstack/health >/dev/null; do sleep 1; done

echo "== an empty account is clean"
$lab check

echo "== up"
$lab up

echo "== load, with the script that runs on the EC2 machine"
LAB_HOME=$(mktemp -d)
export LAB_HOME
stack=$(aws cloudformation describe-stacks --stack-name million-requests-lab --query 'Stacks[0].Outputs' --output json)
value() { jq -r --arg k "$1" '.[] | select(.OutputKey == $k).OutputValue' <<<"$stack"; }
cat >"$LAB_HOME/env" <<EOF
export BUCKET=million-requests-lab-000000000000-us-east-1
export API_FUNCTION=$(value ApiFunction)
export API_URL=$(value ApiUrl)
export TABLE_NAME=$(value Table)
EOF
# The emulator starts one container per Lambda instance, so keep it small.
CONNECTIONS=4 bash infra/aws/generator.sh emulated "$requests" "$rate"
$lab fetch emulated

echo "== the check must fail while the lab is up"
# LocalStack ignores the tags that a template gives to an instance. AWS does not.
aws ec2 create-tags --resources "$(value GeneratorId)" --tags Key=Project,Value=million-requests-lab
if $lab check 2>&1 | tee "$LAB_HOME/check.txt"; then echo "check did not notice a running lab" >&2; exit 1; fi
for what in stack bucket functions queues tables 'log groups' instances networks roles 'instance profiles'; do
  grep -q "^!  $what:" "$LAB_HOME/check.txt" || { echo "check did not see: $what" >&2; exit 1; }
done

echo "== down"
$lab down

echo "== the check must fail for one forgotten table"
aws dynamodb create-table --table-name million-requests-lab-forgotten --billing-mode PAY_PER_REQUEST \
  --attribute-definitions AttributeName=id,AttributeType=S --key-schema AttributeName=id,KeyType=HASH >/dev/null
if $lab check; then echo "check did not notice the table" >&2; exit 1; fi
aws dynamodb delete-table --table-name million-requests-lab-forgotten >/dev/null

echo "== the check must fail when it cannot look"
if AWS_ENDPOINT_URL_LAMBDA=http://localhost:1 $lab check; then echo "check called an error clean" >&2; exit 1; fi
rm -rf "$LAB_HOME" results/aws-emulated
echo "passed"
