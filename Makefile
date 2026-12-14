GO ?= go
OUT ?= /tmp/prism-out
TF ?= terraform
TF_ENV ?= dev
TF_DIR ?= infra/environments/$(TF_ENV)
REGION ?= ap-south-1
TAG ?= $(shell git rev-parse --short HEAD)
ECR ?= $(shell aws sts get-caller-identity --query Account --output text 2>/dev/null).dkr.ecr.$(REGION).amazonaws.com
API_REPO ?= $(ECR)/prism-$(TF_ENV)-api
WORKER_REPO ?= $(ECR)/prism-$(TF_ENV)-worker
API ?= http://localhost:8080
N ?= 15
C ?= 4

.PHONY: build test fmt vet tidy check worker-local images image-api image-worker ecr-login push-images tf-fmt tf-validate tf-bootstrap tf-init tf-plan tf-apply tf-destroy url deploy deploy-crash load-test poison teardown

build:
	$(GO) build ./...

test:
	$(GO) test -race ./...

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

tidy:
	$(GO) mod tidy

check: fmt vet test

worker-local:
	@test -n "$(IN)" || { echo "usage: make worker-local IN=clip.mp4 [OUT=/tmp/prism-out]"; exit 1; }
	$(GO) run ./services/worker/cmd/worker -local "$(IN)" -out "$(OUT)"

# --- images ------------------------------------------------------------------
# Both images are linux/arm64 because the ECS tasks are Graviton. Docker Desktop
# and CI need qemu for this; on an arm64 host it is native.

images: image-api image-worker

image-api:
	docker build -t $(API_REPO):$(TAG) -f services/api/Dockerfile .

image-worker:
	docker build -t $(WORKER_REPO):$(TAG) -f services/worker/Dockerfile .

ecr-login:
	@test -n "$(ECR)" || { echo "no ECR host: run make with AWS credentials or ECR=..."; exit 1; }
	@aws ecr get-login-password --region $(REGION) | docker login --username AWS --password-stdin $(ECR)

push-images: images ecr-login
	docker push $(API_REPO):$(TAG)
	docker push $(WORKER_REPO):$(TAG)

# --- terraform ---------------------------------------------------------------

tf-fmt:
	$(TF) fmt -recursive infra

# Offline: downloads providers and validates every module and the selected
# environment. Does not read or write anything in AWS.
tf-validate: tf-fmt
	@set -e; for d in infra/bootstrap infra/modules/* infra/environments/*; do \
		echo "== $$d"; \
		$(TF) -chdir=$$d init -backend=false -input=false >/dev/null; \
		$(TF) -chdir=$$d validate; \
	done

# One-time, with admin credentials. Creates state bucket, lock table, CI role.
tf-bootstrap:
	$(TF) -chdir=infra/bootstrap init -input=false
	$(TF) -chdir=infra/bootstrap apply -auto-approve

tf-init:
	$(TF) -chdir=$(TF_DIR) init -input=false -reconfigure \
		-backend-config="bucket=$$($(TF) -chdir=infra/bootstrap output -raw state_bucket)" \
		-backend-config="key=$(TF_ENV)/terraform.tfstate" \
		-backend-config="region=$(REGION)" \
		-backend-config="dynamodb_table=$$($(TF) -chdir=infra/bootstrap output -raw lock_table)" \
		-backend-config="encrypt=true"

tf-plan: tf-init
	$(TF) -chdir=$(TF_DIR) plan -input=false -var-file=$(TF_ENV).tfvars -out=plan.tfplan

tf-apply: tf-init
	$(TF) -chdir=$(TF_DIR) apply -input=false -var-file=$(TF_ENV).tfvars -auto-approve

tf-destroy: tf-init
	$(TF) -chdir=$(TF_DIR) destroy -input=false -var-file=$(TF_ENV).tfvars -auto-approve

# --- rollouts ----------------------------------------------------------------
# Where CodeDeploy is available it owns the API service (CODE_DEPLOY
# controller), so a rollout is an apply (registers the new task definition) plus
# create-deployment. Where it is not, scripts/deploy.sh falls back to an ECS
# rolling deployment. Push the images for the tag first:
# make push-images TAG=$(TAG).

deploy: tf-init
	bash scripts/deploy.sh $(TF_ENV) $(TAG)

# Same tag, SIMULATE_CRASH=1: /healthz returns 500, the 5xx alarm fires and
# CodeDeploy rolls traffic back to blue.
deploy-crash: tf-init
	bash scripts/deploy.sh $(TF_ENV) $(TAG) crash

# --- demo helpers ------------------------------------------------------------

# Pass the ALB DNS name: make load-test API=http://$(terraform -chdir=infra/environments/dev output -raw alb_dns_name)
url:
	@terraform -chdir=$(TF_DIR) output -raw alb_dns_name

load-test:
	$(GO) run ./scripts/loadtest -api $(API) -n $(N) -concurrency $(C)

poison:
	bash scripts/inject_poison_pill.sh $(API)

teardown: tf-init
	bash scripts/teardown.sh $(TF_ENV)
