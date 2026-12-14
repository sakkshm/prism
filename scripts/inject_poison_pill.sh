#!/usr/bin/env bash
# Upload a file that looks like a video but is not one. The worker fails it on
# every delivery, so after maxReceiveCount=3 SQS moves the message to the DLQ
# and the prism-<env>-dlq-depth alarm fires.
#
# usage: scripts/inject_poison_pill.sh [api-base-url] [timeout-seconds]
set -euo pipefail

api=${1:-http://localhost:8080}
timeout=${2:-360}
api=${api%/}

for bin in curl jq; do
  command -v "$bin" >/dev/null || { echo "missing $bin" >&2; exit 1; }
done

name="poison-$(date +%s).mp4"
created=$(curl -fsS -X POST "$api/v1/jobs" \
  -H 'Content-Type: application/json' \
  -d "{\"filename\":\"$name\",\"size_bytes\":4096}")
id=$(jq -r .job_id <<<"$created")
url=$(jq -r .upload_url <<<"$created")
type=$(jq -r .content_type <<<"$created")

echo "job $id ($name)"

# A real mp4 starts with a ftyp box. These bytes are plain text, so ffprobe
# rejects the file before any transcoding starts.
curl -fsS -X PUT "$url" -H "Content-Type: $type" \
  --data-binary 'this is not an mp4, only a trigger for the dead-letter path' \
  -o /dev/null

deadline=$((SECONDS + timeout))
last=""
status=PENDING
while [ "$SECONDS" -lt "$deadline" ]; do
  status=$(curl -fsS "$api/v1/jobs/$id" | jq -r .status)
  if [ "$status" != "$last" ]; then
    echo "  status: $status"
    last=$status
  fi
  case "$status" in
    FAILED) break ;;
    COMPLETED) echo "unexpected: the poison pill transcoded" >&2; exit 1 ;;
  esac
  sleep 5
done

if [ "$status" != "FAILED" ]; then
  echo "timed out with status $status; the retries take about 3 minutes" >&2
  exit 1
fi

cat <<'EOF'

The job is FAILED. The message is not deleted, so SQS redelivers it until
maxReceiveCount (3) is reached and then moves it to prism-<env>-dlq.
With the dev environment (swap dev for prod below if needed):

  aws sqs get-queue-attributes \
    --queue-url "$(terraform -chdir=infra/environments/dev output -raw dlq_url)" \
    --attribute-names ApproximateNumberOfMessages

  aws cloudwatch describe-alarms --alarm-names prism-dev-dlq-depth \
    --query 'MetricAlarms[0].StateValue'

Or watch the "Dead-letter queue" widget on the prism-ops-dev dashboard.
EOF
