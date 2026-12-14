# prism

Event-driven video transcoding and thumbnail extraction on AWS, written in Go
and provisioned with Terraform. Upload from the browser, get adaptive HLS and
three WebP thumbnails, watch the pipeline scale from zero while it works.

Deployed region: `ap-south-1` (Mumbai). Live dev URL after `make deploy` is the
`alb_url` output. The dev stack is up at the time of writing:

```
http://prism-dev-464367049.ap-south-1.elb.amazonaws.com
```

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

## API

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/v1/jobs` | `{filename,size_bytes}` returns `job_id`, `key`, presigned `upload_url`, `content_type`, `expires_in` |
| `GET` | `/v1/jobs` | Latest 50 jobs for the console |
| `GET` | `/v1/jobs/{id}` | Status, metadata, renditions, media paths |
| `GET` | `/v1/jobs/{id}/media/{path}` | HLS playlists, segments, WebP thumbnails |
| `GET` | `/v1/metrics` | Queue visible/in-flight, DLQ depth, running workers, revision |
| `GET` | `/healthz` | ALB health check |
| `GET` | `/` | Embedded console |

Accepted: mp4, mov, webm, mkv. Upload limit 512 MB, presign TTL 15 minutes,
job TTL 7 days.

## Well-Architected mapping

| Pillar | What prism does | Evidence |
| --- | --- | --- |
| Operational excellence | Immutable SHA image tags, one `make deploy` path, Terraform remote state with locking, CI runs gofmt, vet, race tests, gitleaks and Trivy, dashboard, three alarms and a documented runbook | `.github/workflows/`, `scripts/deploy.sh`, `docs/viva-runbook.md` |
| Security | GitHub OIDC instead of stored keys, separate execution, API and worker roles, private buckets with SSE-KMS, queue policy scoped to the raw bucket, worker SG with no ingress, API reachable only through the ALB | `infra/bootstrap/main.tf`, `infra/modules/compute/main.tf`, `infra/modules/messaging/main.tf` |
| Reliability | At-least-once SQS with DLQ after 3 deliveries, conditional DynamoDB claim, 20-second visibility heartbeat, stale-claim recovery, API health check with a 30-second grace period, scale-to-zero workers | `services/worker/internal/consumer/`, `infra/modules/messaging/main.tf` |
| Performance efficiency | Direct-to-S3 presigned uploads, arm64 Fargate for ffmpeg, two HLS renditions, S3 and DynamoDB gateway endpoints, queue-depth scaling with a 30-second scale-out cooldown | `infra/modules/networking/main.tf`, `infra/modules/compute/main.tf` |
| Cost optimization | No NAT, no CloudFront, no RDS, DynamoDB on-demand and S3 TTL, workers at zero when idle, 1-day raw and 30-day output lifecycles, $1 monthly budget | `docs/cost-estimate.md`, `infra/modules/observability/main.tf` |
| Sustainability | Scale to zero, short retention, small task shapes, no idle database server | `infra/environments/dev/dev.tfvars`, `infra/modules/storage/main.tf` |

## Repository layout

```
services/api        Go API, embedded console, media proxy
services/worker     SQS consumer, ffprobe/ffmpeg pipeline, EMF telemetry
internal/job        Shared DynamoDB job model
internal/awsx       AWS SDK adapters behind interfaces
infra/bootstrap     State bucket, lock table, GitHub OIDC role
infra/modules       networking, storage, messaging, compute, cicd, observability
infra/environments  dev and prod values (prod is parity only, never applied)
scripts             deploy, load test, poison pill, teardown
docs                architecture, cost estimate, viva runbook
```

## Known limitations

- CodeDeploy is blocked account-wide with `SubscriptionRequiredException`. The
  blue/green module and deploy path exist, but the dev stack uses ECS rolling
  deployments (`enable_codedeploy = false`).
- HTTP only; no domain or certificate.
- The console has no authentication and job listing uses a `Scan`, both correct
  for a public demo and both documented upgrade paths.
- `prod` is not applied and is not yet hardened beyond dev.

Costs and regional prices: [docs/cost-estimate.md](docs/cost-estimate.md).
Viva questions, demo script and failure drills:
[docs/viva-runbook.md](docs/viva-runbook.md).
