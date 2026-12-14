#!/usr/bin/env bash
# Destroy one environment. Everything the stack created goes, including the
# buckets and the job table. The bootstrap state (state bucket, lock table,
# OIDC provider and CI role) lives in infra/bootstrap and survives on purpose;
# destroy it separately with `terraform -chdir=infra/bootstrap destroy`.
#
# usage: scripts/teardown.sh <dev|prod>
set -euo pipefail

env=${1:?usage: scripts/teardown.sh <dev|prod>}

case "$env" in
  dev | prod) ;;
  *) echo "unknown env: $env" >&2; exit 1 ;;
esac

dir="infra/environments/$env"
test -f "$dir/$env.tfvars" || { echo "missing $dir/$env.tfvars; run from the repo root" >&2; exit 1; }

cat <<EOF
About to destroy every prism-$env resource:
  - ECS services and cluster, ALB, target groups, autoscaling
  - S3 buckets (uploads and rendered outputs are deleted)
  - DynamoDB job table, SQS queues, KMS key
  - CloudWatch dashboard, alarms, log groups, CodeDeploy resources

The remote state backend and the GitHub OIDC role are not touched.
EOF

printf 'Type %s to continue: ' "$env"
read -r answer
if [ "$answer" != "$env" ]; then
  echo "aborted"
  exit 1
fi

terraform -chdir="$dir" destroy -input=false -auto-approve -var-file="$env.tfvars"
