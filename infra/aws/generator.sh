#!/usr/bin/env bash
# Runs on the load generator: sends the load, verifies it and saves the result.
#   generator.sh <name> <requests> <rate>
set -euo pipefail
name=$1 requests=$2 rate=$3
lab=${LAB_HOME:-/opt/lab}
. "$lab/env"
cd "$lab"

for file in loadgen verify; do
  aws s3 cp --quiet "s3://$BUCKET/bin/$file" "$file"
  chmod +x "$file"
done
ulimit -n 65535 2>/dev/null || true

API_TOKEN=$(aws lambda get-function-configuration --function-name "$API_FUNCTION" --query Environment.Variables.API_TOKEN --output text)
export API_TOKEN

save() { aws s3 cp --quiet --recursive "results/$name" "s3://$BUCKET/results/$name"; }

./loadgen -url "${API_URL%/}/v1/events" -run "$name" -requests "$requests" -rate "$rate" -connections "${CONNECTIONS:-512}"
save
status=0
./verify -dir "results/$name" -every 10s -idle 3m || status=$?
save
exit "$status"
