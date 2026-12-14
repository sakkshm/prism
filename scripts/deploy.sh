#!/usr/bin/env bash
# Apply a new image tag with Terraform, then hand the freshly registered API
# task definition to CodeDeploy.
#
# The API service uses the CODE_DEPLOY controller, so
# `aws ecs update-service --force-new-deployment` is refused by ECS. Every
# rollout goes through here.
#
# usage: scripts/deploy.sh <dev|prod> <tag> [crash]
#   crash  registers the API task with SIMULATE_CRASH=1 to prove rollback
set -euo pipefail

env=${1:?usage: scripts/deploy.sh <env> <tag> [crash]}
tag=${2:?usage: scripts/deploy.sh <env> <tag> [crash]}
mode=${3:-good}

case "$env" in
  dev | prod) ;;
  *) echo "unknown env: $env" >&2; exit 1 ;;
esac

crash=false
if [ "$mode" = "crash" ]; then
  crash=true
fi

dir="infra/environments/$env"

terraform -chdir="$dir" apply -input=false -auto-approve \
  -var-file="$env.tfvars" \
  -var "api_image_tag=$tag" \
  -var "worker_image_tag=$tag" \
  -var "simulate_crash=$crash"

app=$(terraform -chdir="$dir" output -raw codedeploy_app_name)
task_def=$(terraform -chdir="$dir" output -raw api_task_definition_arn)

# Accounts where CodeDeploy is unavailable use the ECS rolling controller.
# Terraform ignores the service's task_definition, so roll it here instead.
if [ -z "$app" ]; then
  cluster=$(terraform -chdir="$dir" output -raw cluster_name)
  service=$(terraform -chdir="$dir" output -raw api_service_name)

  aws ecs update-service \
    --cluster "$cluster" \
    --service "$service" \
    --task-definition "$task_def" \
    --force-new-deployment \
    --query 'service.serviceName' --output text

  echo "ECS rolling deployment started (CodeDeploy disabled)"
  exit 0
fi

group=$(terraform -chdir="$dir" output -raw codedeploy_deployment_group_name)

appspec=$(jq -cn --arg td "$task_def" '{
  version: 0.0,
  Resources: [{
    TargetService: {
      Type: "AWS::ECS::Service",
      Properties: {
        TaskDefinition: $td,
        LoadBalancerInfo: { ContainerName: "api", ContainerPort: 8080 }
      }
    }
  }]
}')

revision=$(jq -cn --arg content "$appspec" '{
  revisionType: "AppSpecContent",
  appSpecContent: { content: $content }
}')

aws deploy create-deployment \
  --application-name "$app" \
  --deployment-group-name "$group" \
  --description "prism $env $tag ($mode)" \
  --revision "$revision" \
  --query deploymentId --output text
