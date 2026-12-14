# prism

Event-driven video transcoding and thumbnail extraction on AWS, written in Go
and provisioned with Terraform. Upload from the browser, get adaptive HLS and
three WebP thumbnails, watch the pipeline scale from zero while it works.

## How it works

```
browser --presigned PUT--> S3 raw (SSE-KMS)
                              |
                              | ObjectCreated, uploads/*.mp4|mov|webm|mkv
                              v
                            SQS jobs --> DLQ (maxReceiveCount 3) --> alarm
                              |
                              v
                    ECS Fargate workers (arm64, 0..6)
                    claim in DynamoDB, heartbeat every 20s
                    ffprobe, ffmpeg, HLS 720p+480p, 3 WebP images
                              |
                              v
                    S3 processed --> API media proxy --> hls.js player
```

The API is one Go binary that serves the JSON routes, the embedded console and
the media proxy behind an ALB. Workers are stateless. There is no NAT gateway,
no separate frontend tier and no database server.

More detail: [docs/architecture.md](docs/architecture.md).

## Quickstart

Prerequisites: Go 1.25+, Terraform 1.9+, AWS CLI v2 with credentials, Docker
with buildx, `ffmpeg`, `jq`, and qemu binfmt for arm64 builds
(`docker run --privileged --rm tonistiigi/binfmt --install arm64`).

```bash
# One time: state bucket, lock table, GitHub OIDC role
make tf-bootstrap
gh variable set AWS_CI_ROLE_ARN -R <owner>/prism \
  -b "$(terraform -chdir=infra/bootstrap output -raw ci_role_arn)"

# Infrastructure
make tf-init
make tf-apply

# Images for this commit, then rollout
make push-images TAG=$(git rev-parse --short HEAD)
make deploy TAG=$(git rev-parse --short HEAD)
make url
```

Local checks before pushing:

```bash
make check            # gofmt, vet, test -race ./...
make tf-validate      # every module and environment, offline
```

Demo helpers:

```bash
make load-test API=http://<alb> N=15 C=4   # burst uploads, watch 0 -> 6 -> 0
make poison API=http://<alb>               # 3 retries, then the DLQ and alarm
make teardown                              # destroy everything that bills
```

`make destroy` is destructive and is only run on request.
