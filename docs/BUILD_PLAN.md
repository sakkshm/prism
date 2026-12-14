# prism: build plan

Derived from `docs/PLAN.md`. That file stays the locked architecture and rubric
map. This file is the order of work, the contracts, and the gates that prove each
piece works.

Environment facts verified on this machine:

| Tool | Version | Note |
| --- | --- | --- |
| Go | 1.25.4 | linux/amd64 |
| Terraform | 1.14.7 | |
| AWS CLI | 2.28.13 | credentials currently expired (InvalidClientTokenId) |
| ffmpeg / ffprobe | 6.1.1 | libx264, libwebp, `tile`, `select`, `thumbnail` present |
| Docker | 28.3.2, buildx 0.22 | no arm64 emulation registered yet |
| git | 2.43.0 | repo is not initialized |

Decisions already taken: deploy region is **ap-south-1**. The worker is built and
proven locally first; Terraform starts once AWS credentials are available.

## 1. Ground rules

- `docs/PLAN.md` is the locked design. Keep its architecture and module names.
- One Go module at the repo root (`go.mod`). Two binaries, one `go test ./...`.
  The only shared package is `internal/job` (the DynamoDB item).
- No new Go dependencies beyond AWS SDK v2. Routing is stdlib `http.ServeMux`
  with Go 1.22 patterns (`GET /v1/jobs/{id}`). No ORM, config, or logging
  library.
- Every milestone has a check that proves it. A milestone is not done until that
  check is run and passes.

## 2. Locked design decisions

| Decision | Choice | Reason |
| --- | --- | --- |
| HLS playback delivery | API streams processed files: `GET /v1/jobs/{id}/media/{path...}` reads S3 with the task role | A presigned `master.m3u8` is useless: hls.js then fetches `720p/seg_001.ts` unsigned and gets 403. Presigning every segment means rewriting every playlist per request. One proxy handler replaces all of it. Raw uploads stay presigned PUT, which is the graded zero-proxy story. |
| Raw upload encryption | Bucket default SSE-KMS, presign a plain PUT | Signed SSE headers force the browser to send headers that CORS must allow. Default encryption does the same job with fewer moving parts. |
| Job listing | `Scan` with `Limit=50`, sorted in Go | No GSI, correct at demo scale. Documented upgrade path in the runbook. |
| Claim / duplicate handling | `attribute_exists(job_id) AND (status = :pending OR claimed_at < :stale)` | Handles first claim, duplicate delivery, and a worker that died mid-transcode, in one expression. |
| Transcode shape | Two `ffmpeg` invocations, one per rendition; Go writes `master.m3u8` | The single-pass `-filter_complex` + `var_stream_map` version is faster but is the usual place to lose an afternoon. Two passes are debuggable; the master playlist is eight lines of Go. |
| Worker task size | 1 vCPU / 2 GB, autoscale `min=0 max=6` | 6 x 1 vCPU fits the default 6 vCPU Fargate quota. 6 x 2 vCPU would be throttled mid-demo. |
| CodeDeploy scope | API service only | Blue/green needs a target group; the worker has no ALB. |
| Terraform vs CodeDeploy ownership | Terraform registers task definitions (`image_tag` var); CodeDeploy shifts traffic; the ECS service uses `lifecycle { ignore_changes = [task_definition, load_balancer] }` | Without this, `terraform plan` shows permanent drift after every deploy and contradicts the zero-drift artifact. |
| HTTPS | HTTP :80 only | No domain or ACM certificate. Documented limitation, not a bug. |

## 3. Build order

### M0: Skeleton

`git init`, `.gitignore`, `go.mod`, `Makefile`, stub `README.md`, then a branch
per workstream (rubric item 8 grades branch history):

`feat/video-worker`, `feat/api-console`, `feat/terraform-modules`, `feat/cicd-codedeploy`.

Gate: `go build ./...` and `go vet ./...` pass.

### M1: Shared job model and the worker, local

No AWS calls. Details in section 4.

Gate: `go test -race ./...` passes with real ffmpeg, and
`go run ./services/worker/cmd/worker -local clip.mp4 -out /tmp/prism-out`
produces a playable HLS stream plus three WebP files.

### M2: Terraform spine (needs credentials)

`infra/bootstrap` plus `networking`, `storage`, `messaging` for dev only. This
exists to prove the two integrations that always break:

- S3 `ObjectCreated` notification filtered on `uploads/` and the four video
  extensions reaches `prism-jobs-dev`.
- The SQS queue policy (`aws:SourceArn` on the bucket) and the CMK key policy
  together let S3 publish to a KMS-encrypted queue. This 403s silently if the
  key policy is missing the S3 service principal.

Gate:

```
aws s3 cp sample.mp4 s3://prism-raw-dev-<account>/uploads/test-1/sample.mp4
aws sqs receive-message --queue-url <main>
```

The message arrives once, `ApproximateNumberOfMessagesVisible` returns to 0, and
the bucket lifecycle rule still expires `uploads/` after 1 day.

### M3: Worker runtime and API runtime against real AWS

- `internal/consumer`: long poll (`WaitTimeSeconds=20`), heartbeat goroutine,
  claim, download, probe, transcode, upload, `COMPLETED`, delete.
- `internal/telemetry`: one EMF JSON line per job (`VideosTranscoded`,
  `TranscodeDurationMs`, `OutputCompressionPct`, `DLQMessages`).
- `services/api`: `POST /v1/jobs`, `GET /v1/jobs`, `GET /v1/jobs/{id}`,
  `GET /v1/jobs/{id}/media/{path...}`, `GET /v1/metrics`, `GET /healthz`,
  `GET /` (embedded UI). Store behind interfaces so tests use fakes.
- `module.compute`: ECR x2, ECS cluster, task definitions, API service behind an
  ALB with blue/green target groups, worker service with autoscaling,
  `assign_public_ip = true`, no inbound rules on the worker SG.

Gate: ALB DNS returns 200 from `/healthz`, and `make deploy` brings up the API
from a pushed image.

### M4: Embedded console

`index.html`, `style.css`, `app.js`, vendored `hls.light.min.js`. Drag-and-drop
upload with XHR progress, 3s metrics polling strip, job list with status badges,
hls.js player, poster/card/storyboard display.

Gate: from the ALB URL, an upload moves `PENDING -> PROCESSING -> COMPLETED`, the
stream plays, and all three images render.

### M5: Observability and autoscaling

`module.observability`: SNS topic, DLQ depth alarm, API 5xx and unhealthy-host
alarms, dashboard, AWS Budget. Application Auto Scaling target tracking on the
`AWS/SQS` `ApproximateNumberOfMessagesVisible` metric with scale-out and
scale-in cooldowns.

Gate: 15 uploads drive `RunningTaskCount` up and it drains back to 0. A poison
pill reaches `ApproximateReceiveCount` 3, lands in the DLQ, the alarm goes to
`ALARM`, and SNS mail arrives.

### M6: CodeDeploy blue/green

`module.cicd`: CodeDeploy application and deployment group,
`deployment_controller = CODE_DEPLOY`, production listener to the blue target
group, test listener to green, `deployment_circuit_breaker` enabled, alarm
configuration. `SIMULATE_CRASH=true` makes `/healthz` return 500.

Gate: a good revision deploys, a bad revision trips the alarm and traffic
returns to blue.

Operational note: once the controller is `CODE_DEPLOY`, ECS refuses
`aws ecs update-service --force-new-deployment`. Every rollout goes through
`aws deploy create-deployment`, so the Makefile gets a `make deploy` target for
it.

ECS `deployment_circuit_breaker` does not apply to a `CODE_DEPLOY` service, so
the equivalent guard is CodeDeploy `auto_rollback` on `DEPLOYMENT_FAILURE` and
`DEPLOYMENT_STOP_ON_ALARM`, wired to the API 5xx and unhealthy-host alarms.

### M7: CI/CD

- `ci-security.yml`: gofmt check, `go vet`, `go test -race ./...`, gitleaks,
  Trivy filesystem and image scan, buildx arm64 build pushed to ECR tagged with
  the git SHA, all through GitHub OIDC (no stored keys).
- `cd-deploy.yml`: OIDC assume role, `terraform apply -var image_tag=$SHA`, then
  `create-deployment` with the new task definition ARN.

Gate: green PR run, deploy on main, and a `SIMULATE_CRASH` dispatch rolls back.

### M8: Scripts, docs, teardown

- `scripts/load_test.go`: concurrent presign, PUT and status poll; generates
  testsrc clips with ffmpeg so no binaries land in git.
- `scripts/inject_poison_pill.sh`: presign, then PUT truncated bytes as `.mp4`.
- `docs/architecture.md` (mermaid diagram), `docs/cost-estimate.md` (ap-south-1
  prices), `docs/viva-runbook.md`, README Well-Architected table.
- `prod.tfvars` exists for parity but is never applied, to stay inside budget.

Gate: `terraform destroy` completes, and the docs quote prices for the region
actually deployed.

## 4. Worker design detail

### Files

```
services/worker/
  cmd/worker/main.go              flags: -local <file> -out <dir>   (no AWS)
                                        -once                        (one message, then exit)
  internal/config/config.go       QUEUE_URL, RAW_BUCKET, PROCESSED_BUCKET, TABLE, WORK_DIR
  internal/transcoder/probe.go    ffprobe JSON -> Media{Duration, Width, Height, Container, Bytes}
  internal/transcoder/transcode.go two HLS passes, three WebP outputs, master.m3u8
  internal/transcoder/ffmpeg.go   exec wrapper, keeps last 4 KB of stderr for errors
  internal/transcoder/transcode_test.go
  internal/consumer/consumer.go   poll, claim, heartbeat, orchestrate, delete
  internal/consumer/consumer_test.go
  internal/store/store.go         DynamoDB claim/complete/fail behind an interface
  internal/storage/blob.go        S3 download/upload behind an interface
  internal/telemetry/emf.go       one EMF JSON line per job
  Dockerfile                      golang:1.25-alpine -> alpine:3.20 + ffmpeg
```

### Interfaces (tests use plain fakes, no mock library)

```go
type Queue interface {
    Receive(ctx) ([]Message, error)          // Message: Body, ReceiptHandle, ReceiveCount
    Delete(ctx, receiptHandle string) error
    ExtendVisibility(ctx, receiptHandle string, seconds int32) error
}

type JobStore interface {
    Claim(ctx, jobID, owner string) (job.Job, error)  // ErrAlreadyClaimed / ErrNotFound
    Complete(ctx, jobID string, r transcoder.Result) error
    Fail(ctx, jobID, reason string) error
}

type Blob interface {
    Download(ctx, bucket, key, path string) error
    UploadDir(ctx, bucket, prefix, dir string) error
}
```

### Claim semantics

```
attribute_exists(job_id) AND (status = :pending OR claimed_at < :stale)
```

`ErrAlreadyClaimed` then read the status:

- `COMPLETED`, or `PROCESSING` with a fresh `claimed_at`: delete the message as a
  duplicate.
- anything else: return the error and let SQS redeliver.

`:stale` is now minus 10 minutes, so a worker that died mid-transcode gets the
job re-claimed instead of poisoning the message forever.

### Heartbeat

Ticker at 20s calling `ExtendVisibility`, in a goroutine with a stop channel.
The test uses a 20ms interval and a processor blocked on a channel, then asserts
at least two extends. This is the only way to test the thing that prevents
duplicate FFmpeg runs.

### Retry and DLQ behavior

An unparseable file is deliberately not special-cased. It fails, SQS redelivers,
and when `ApproximateReceiveCount >= 3` the consumer calls `Fail` (so the UI does
not lie) and returns the error so SQS routes it to the DLQ. A production system
would treat bad input as non-retryable; here the retries are the demo. Say that
in the viva runbook.

### FFmpeg plan

- Probe: `ffprobe -v error -print_format json -show_format -show_streams`. Reject
  if there is no `video` stream, duration under 0.5s, or the container is outside
  mp4/mov/webm/matroska.
- Two passes, `-preset veryfast`, `-g 48 -keyint_min 48 -sc_threshold 0` so
  segments cut on keyframes, `-hls_time 6 -hls_playlist_type vod
  -hls_flags independent_segments`.
- 720p: `scale=-2:720`, `-crf 21 -maxrate 2800k -bufsize 5600k`.
  480p: `scale=-2:480`, `-crf 22 -maxrate 1400k -bufsize 2800k`.
  Audio `-c:a aac -b:a 128k -ac 2`; a source without audio simply produces none.
- Poster: `-ss <0.2*D>` before `-i`, then
  `scale=1280:720:force_original_aspect_ratio=decrease,pad=1280:720:(ow-iw)/2:(oh-ih)/2`,
  WebP quality 85.
- Card: same filters at 320x180, quality 80.
- Storyboard: `-vf "fps=9/<D>,scale=320:180,tile=3x3" -frames:v 1`, one decode
  pass, exactly nine evenly spaced frames.
- `master.m3u8` is written by Go with `BANDWIDTH` and `RESOLUTION` only. The
  `CODECS` attribute is optional and a mismatch with the real x264 profile and
  level is a classic reason Safari refuses to play. hls.js does not need it.

### Gate for M1

1. Synthetic 6s `testsrc2` + `sine` clip generated by ffmpeg in the test.
2. Every expected output file exists.
3. `ffprobe` reports 1280x720 for the 720p playlist and 854x480 for the 480p one.
4. Poster is 1280x720, card is 320x180, storyboard is 960x540 with one frame.
5. `master.m3u8` starts with `#EXTM3U` and references both rendition playlists.
6. A text file renamed `.mp4` is rejected by probe.
7. Consumer tests: duplicate delivery deleted, stale claim re-claimed, third
   receive marks `FAILED`, heartbeat extends at least twice.
8. `go run ./services/worker/cmd/worker -local clip.mp4 -out /tmp/prism-out`
   plus `python3 -m http.server` in that directory plays in a browser.

## 5. Known traps

- **arm64 local builds** need
  `docker run --privileged tonistiigi/binfmt --install arm64`. Alternative: build
  x86 locally, arm64 only in CI.
- **Bucket names** like `prism-raw-dev` are not globally unique. Append
  `data.aws_caller_identity.current.account_id`.
- **CodeDeploy and Terraform drift**, plus the refused `force-new-deployment`.
  Covered by the `ignore_changes` decision and `make deploy`.
- **CMK key policy** must allow the S3, SQS and CloudWatch Logs service
  principals, or notifications and log shipping fail without an obvious error.
- **S3 notification ordering**: attach the queue policy before the bucket
  notification, with explicit `depends_on` inside `messaging`.
- **Fargate vCPU quota** is 6 for a new account in many regions. Using 1 vCPU
  tasks keeps `max=6` inside it. Verify on the real account before the demo.
- **Short clips** under about 1s make `tile` pad with black. Cosmetic only.
- **Cost doc** must quote ap-south-1 prices. The numbers in `docs/PLAN.md` are
  us-east-1.

## 6. Explicitly cut

- `BacklogPerTask` custom metric. It needs a publisher (Lambda or
  `PutMetricData` from workers) to exist. Queue-depth target tracking covers the
  demo and the viva answer.
- A local no-AWS dev mode for the API. It would be a fake store that exists only
  to be thrown away. Handler tests use fakes; everything else runs against the
  dev stack.
- CDN-loaded hls.js. Vendor the file so the demo does not depend on internet
  egress during the viva.
- Applying `prod`. The tfvars file exists for parity only.

## 7. Open items

- Real AWS credentials for the friend's account, with permission to create VPC,
  ECS, ECR, S3, DynamoDB, SQS, KMS, IAM, CodeDeploy, CloudWatch and Budgets.
- Confirm the Fargate vCPU quota in ap-south-1 once credentials exist.
- A sample video (a few MB) for the live demo. `scripts/load_test.go` generates
  synthetic clips; a real clip is better for the poster and storyboard.
