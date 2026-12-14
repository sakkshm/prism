# `prism`: Event-Driven Video Transcoding & Thumbnail Extraction Pipeline

## 1. System Overview & End-to-End Architecture

`prism` is a cloud-native, asynchronous video processing pipeline (modeled after YouTube's ingestion & media worker architecture) built in Go, featuring an embedded operational web console and provisioned via modular Terraform directly on AWS.

### End-to-End Data & Control Flow
1. **Control Plane & Embedded Web UI (`services/api` on ECS Fargate behind ALB):**
   - Serves an embedded (`//go:embed`) single-page **Operations & Upload Console** at `GET /` (zero Node.js build step, zero separate S3/CloudFront hosting cost, packaged inside the ~15 MB distroless Go binary).
   - Exposes:
     - `POST /v1/jobs`: Validates video metadata (`.mp4`, `.mov`, `.webm`, `.mkv`), mints a 15-minute KMS-signed **S3 Presigned PUT URL**, and registers a `PENDING` job record in DynamoDB with a 7-day TTL.
     - `GET /v1/jobs` & `GET /v1/jobs/{id}`: Returns live job state (`PENDING` -> `PROCESSING` -> `COMPLETED` / `FAILED`), presigned playback URLs for `master.m3u8`, thumbnail strip URLs, video duration/resolution metadata, and transcode latency.
     - `GET /v1/metrics`: Queries live SQS Visible/In-Flight counts, DLQ depth, and active ECS Fargate worker task count so the UI visually tracks queue-depth autoscaling in real time.
     - `GET /healthz`: ALB target group health check endpoint.
   - Deployed via **AWS CodeDeploy Blue/Green** across two ALB target groups (`blue` / `green`) with automated CloudWatch alarm rollback.
2. **Ingress & Decoupling (`S3 Raw -> SQS Main + DLQ`):**
   - Browser UI (or CLI load-tester) uploads raw video directly to `s3://prism-raw-{env}/uploads/{job_id}/{filename}` via XHR/Fetch PUT with live upload progress tracking (zero proxy bottleneck on the API tier).
   - S3 Event Notification (`s3:ObjectCreated:*` filtered by prefix `uploads/` and video suffixes `.mp4`, `.mov`, `.webm`, `.mkv`) publishes directly to **SQS Main Queue** (`prism-jobs-{env}`).
   - Poison messages (corrupt video containers, non-video files disguised as `.mp4`, or simulated worker crashes) fail up to `maxReceiveCount = 3` and route automatically to **SQS Dead-Letter Queue (`prism-dlq-{env}`)**, triggering a **CloudWatch Alarm -> SNS Notification**.
3. **Data Plane (`services/worker` on ECS Fargate ARM64):**
   - Stateless Go workers long-poll SQS (`WaitTimeSeconds = 20`), claim idempotency locks in DynamoDB via conditional writes, and run a background goroutine **visibility heartbeat extender** (`ChangeMessageVisibility` every 20s) so multi-minute video transcodes never trigger duplicate delivery.
   - Streams raw video from S3 to ephemeral task storage, probes stream integrity with `ffprobe` (rejecting spoofed/corrupt files), strips container metadata, and invokes `ffmpeg` to produce:
     - **Adaptive Bitrate (ABR) HLS Streams:** `720p` (`2800 kbps` H.264/AAC), `480p` (`1400 kbps` H.264/AAC), and master playlist (`master.m3u8`).
     - **YouTube-Style Thumbnail & Scrubbing Strip:** `thumb_poster.webp` (1280x720 high-res cover frame at 20% duration), `thumb_sm.webp` (320x180 card thumbnail), and `storyboard.webp` (a 3x3 tiled preview contact sheet extracted across the video timeline).
   - Uploads all HLS segments, playlists, and WebP thumbnails to `s3://prism-processed-{env}/outputs/{job_id}/`, atomically updates DynamoDB (`PENDING -> COMPLETED`), emits custom **CloudWatch Embedded Metric Format (EMF)** telemetry, and deletes the SQS message.
4. **Queue-Depth Autoscaling (`Application Auto Scaling`):**
   - Scales worker tasks from **`0 -> 6` Fargate tasks** using step/target scaling on `ApproximateNumberOfMessagesVisible` (and `BacklogPerTask`), scaling back to **`0`** when the queue drains.

```

---

## 2. Service-by-Service Justification & Quantitative Benchmarks

| Component / Choice | Mandatory / Syllabus Link | Alternative Rejected | Quantitative Benchmark & Engineering Justification |
| --- | --- | --- | --- |
| **Amazon ECS Fargate (Linux/ARM64 Graviton)** | UC15 Mandatory, Unit 4 (CO4) | AWS Lambda / EC2 ASG | **Compute Cost & Media Capacity:** In `us-east-1`, Fargate Linux/ARM64 bills at **$0.03238/vCPU-hr + $0.00356/GB-hr** (~20% lower than x86's $0.04048/vCPU-hr + $0.004445/GB-hr). Video HLS segmentation + multi-frame WebP extraction is sustained CPU-bound work that hits Lambda's 15-minute ceiling and 10 GB `/tmp` cap; Fargate provides **20 GB default ephemeral disk** and predictable multi-core throughput. |
| **Embedded Go UI (`//go:embed`) on `services/api**` | Unit 1 & 4 (CO1, CO4) | Separate React/Next.js S3 + CloudFront stack | **Zero Extra Hosting Cost & Zero Build Step:** Embedding a clean vanilla HTML/CSS/JS console (with `hls.js` playback and thumbnail strip viewer) adds **~30 KB** to the ~15 MB distroless Go binary and incurs **$0.00** additional AWS infrastructure cost. |
| **Public Subnets + S3/DynamoDB VPC Gateway Endpoints** | Unit 1 & 5 (CO1, CO5) | Private Subnets + 2-AZ NAT Gateways | **~48.3% Total Infrastructure Cost Reduction:** Two NAT Gateways cost **$0.045/hr × 2 = $0.090/hr** (~$65.70/mo) plus **$0.045/GB** data processing. S3 and DynamoDB **VPC Gateway Endpoints cost $0.00/hr and $0.00/GB**. Placing Fargate tasks in public subnets with `assign_public_ip = true` ($0.005/hr) and **zero inbound Security Group rules** keeps a 6-hour full stack run at **~$0.58 (~₹49)**. |
| **Amazon SQS Standard + Dead-Letter Queue** | UC15 Mandatory, Unit 1 (CO1) | Direct S3 $\rightarrow$ Lambda / Synchronous API | **Backpressure & Fault Isolation:** Decouples burst video uploads from CPU-heavy FFmpeg transcoding. Long polling (`WaitTimeSeconds=20`) avoids empty `ReceiveMessage` API charges, while `maxReceiveCount=3` isolates corrupt video files into the DLQ without blocking valid jobs. |
| **Amazon DynamoDB (On-Demand)** | UC15 Mandatory, Unit 1 (CO1) | Amazon RDS (MySQL/PostgreSQL) | **Zero Idle Cost & Sub-10ms Conditional Locking:** RDS `db.t4g.micro` incurs hourly compute/storage charges and requires connection pooling (`pgbouncer`) when Fargate bursts from 0 to 6 tasks. DynamoDB On-Demand costs **$0.00 at idle**, supports **native TTL** for automatic job cleanup, and enforces at-most-once job claiming via `ConditionExpression: attribute_not_exists(job_id)`. |
| **Amazon S3 (Raw + Processed Buckets) + KMS CMK** | UC15 Mandatory, Unit 1 & 5 (CO1, CO5) | EFS Shared Filesystem | **11-Nines Durability & Zero-Proxy Presigned Uploads:** Presigned PUT URLs stream large video files directly from the browser to S3 without saturating API container RAM. Encrypted at rest with a Customer Managed KMS Key (`SSE-KMS`, ~$0.0014/hr prorated) plus 1-day lifecycle expiration on `prism-raw`. |
| **Amazon ECR + Multi-Stage Go/Alpine Image** | UC15 Mandatory, Unit 4 & 5 (CO4, CO5) | Docker Hub Public Registry | **Image Size & Cold-Start Benchmark:** Compiling a static Go binary (`CGO_ENABLED=0`) onto `alpine:3.20` with `ffmpeg` yields an image of **~65 MB** (vs. ~450 MB for Ubuntu-based media containers), keeping Fargate `PULLING` latency around **3–5 seconds** and minimizing OS-level CVEs in Trivy scans. |
| **Application Auto Scaling (`QueueDepth` & `BacklogPerTask`)** | UC15 Mandatory, Unit 4 (CO4) | CPU-only Target Tracking | **Why Queue Depth Beats CPU:** CPU metrics lag behind upload bursts by 60–120 seconds, and idle workers sit at 0% CPU. Scaling directly on `ApproximateNumberOfMessagesVisible` triggers scale-out (`0 -> 2 -> 6` tasks) within **~60 seconds** of burst ingestion and scales back to **`0` tasks** when idle. |
| **GitHub Actions (OIDC) + CodeDeploy Blue/Green** | Unit 3 & 5 (CO3, CO5) | Static IAM Keys + Manual `ecs update-service` | **Zero Long-Lived Credentials & Automated Rollback:** GitHub OIDC exchanges short-lived JWTs via AWS STS (`AssumeRoleWithWebIdentity`), eliminating stored `AWS_ACCESS_KEY_ID` secrets. CodeDeploy shifts ALB traffic from Blue to Green target groups and automatically rolls back within **~60 seconds** if a CloudWatch 5xx alarm fires. |

---

## 3. Complete Feature List (`prism`)

1. **Interactive Video Studio & Operations Console (`services/api/web/`):**
* **Drag-and-Drop Video Uploader:** Requests a KMS-signed presigned URL from `POST /v1/jobs` and streams `.mp4` / `.mov` / `.webm` directly to `s3://prism-raw-{env}` with live upload progress.
* **Live Pipeline Telemetry Strip:** Polls `GET /v1/metrics` every 3 seconds to display live **SQS Visible Messages**, **SQS In-Flight Messages**, **DLQ Depth**, and **Active Fargate Worker Tasks (`0` to `6`)** alongside the active **Blue/Green Revision Tag**.
* **Video Player & Thumbnail Inspector:** Displays job state badges (`PENDING` $\rightarrow$ `PROCESSING` $\rightarrow$ `COMPLETED` / `FAILED`), embedded `hls.js` adaptive stream player (`master.m3u8` switching between `720p` and `480p`), extracted `thumb_poster.webp`, `thumb_sm.webp`, and the `3x3` timeline `storyboard.webp`.
* **One-Click Viva Demo Controls:** Built-in **"Inject Poison Pill"** button (uploads a corrupted `.mp4` header to trigger 3 SQS retries $\rightarrow$ DLQ $\rightarrow$ SNS alarm) and **"Burst Upload (15 Videos)"** button to trigger live Fargate autoscaling during your demo.


2. **YouTube-Style Video Transcoder & Thumbnail Generator (`services/worker`):**
* Validates container and video stream headers via `ffprobe` before transcoding.
* Transcodes adaptive HLS renditions (`720p` + `480p` `.ts` segments + `master.m3u8`).
* Extracts a 1280x720 cover thumbnail (`thumb_poster.webp`), 320x180 card thumbnail (`thumb_sm.webp`), and a 3x3 timeline contact sheet (`storyboard.webp`).


3. **SQS Lease Heartbeat & Idempotency Guard:** Background goroutine renews SQS message visibility every 20s during long video transcodes; DynamoDB conditional writes prevent duplicate processing on redelivery.
4. **Custom CloudWatch EMF Telemetry & CLI Stress Suite (`scripts/`):** Emits structured JSON logs directly to CloudWatch Logs that extract `VideosTranscoded`, `TranscodeDurationMs`, `OutputCompressionPct`, and `DLQMessages` metrics, paired with `scripts/load_test.go` for high-concurrency CLI stress runs.

---

## 4. Complete Evaluation Process (Mapped to 70-Mark Rubric & Units 1–5)

| Criterion (Max Marks) | Course Outcomes | Concrete Artifacts & Live Verification Proof |
| --- | --- | --- |
| **1. Problem Understanding & Architecture Design (8)** | CO1 | • `docs/architecture.md` with Multi-AZ VPC diagram (2 AZs, subnets, VPC Gateway Endpoints, ALB, S3 $\rightarrow$ SQS/DLQ $\rightarrow$ ECS Fargate $\rightarrow$ S3/DynamoDB/CloudWatch).<br>

<br>• Explicit 6-pillar AWS Well-Architected mapping table in `README.md`. |
| **2. Correct Implementation of AWS Services (12)** | CO1, CO4 | • Live end-to-end demo via the **`prism` Web Console**: upload a video $\rightarrow$ watch live SQS depth bump $\rightarrow$ Fargate ARM64 worker picks up job $\rightarrow$ adaptive HLS stream (`720p`/`480p`) plays in browser & WebP thumbnails/storyboard render $\rightarrow$ DynamoDB item shows `COMPLETED`. |
| **3. Infrastructure as Code & Automation (10)** | CO2 | • 6 modular Terraform packages (`networking`, `storage`, `messaging`, `compute`, `cicd`, `observability`) + `infra/bootstrap` (S3 remote state + DynamoDB lock table).<br>

<br>• `dev.tfvars` & `prod.tfvars` parity.<br>

<br>• Live proof: `terraform state list` + `terraform plan` showing zero drift. |
| **4. CI/CD Pipeline & Deployment Strategy (10)** | CO3 | • GitHub Actions workflow (`ci-security.yml` + `cd-deploy.yml`) triggered on Git push.<br>

<br>• Immutable Git-SHA tagging in ECR + **AWS CodeDeploy Blue/Green** deployment.<br>

<br>• Live rollback proof: deploy a broken revision (`SIMULATE_CRASH=true`), watch CloudWatch 5xx alarm trigger automatic rollback to Blue. |
| **5. Security & DevSecOps Practices (8)** | CO5 | • Zero AWS keys in repo (`gitleaks` / manual inspection; avoids the 2-mark cap rule).<br>

<br>• GitHub OIDC federation, separate least-privilege IAM roles (`ecsTaskExecutionRole` vs `prismWorkerTaskRole`), KMS CMK encryption on S3/SQS/DynamoDB, restricted Security Groups, and **Trivy** container/Terraform scan report in CI. |
| **6. Monitoring, Logging & Reliability (7)** | CO5 | • CloudWatch Dashboard (`prism-ops-{env}`) + UI Telemetry Strip displaying SQS Queue Depth, Running Fargate Tasks, Transcode Latency (p95), and DLQ count.<br>

<br>• Live failure simulation: click **"Inject Poison Pill"** in UI (or run `inject_poison_pill.sh`) $\rightarrow$ show 3 retries $\rightarrow$ message lands in `prism-dlq` $\rightarrow$ CloudWatch Alarm enters `ALARM` state $\rightarrow$ SNS email received. |
| **7. Cost Awareness & Resource Hygiene (3)** | CO5 | • `docs/cost-estimate.md` with AWS Pricing Calculator breakdown (~$0.58 for 6-hr runtime) + AWS Budget alert ($1.00 threshold).<br>

<br>• Mandatory resource tagging (`Project=prism`, `Environment`, `Owner`).<br>

<br>• Post-viva `make destroy` screenshot showing `Destroy complete!`. |
| **8. Documentation & Version Control (5)** | CO3 | • Clean feature-branch Git history (`feat/video-worker`, `feat/api-console`, `feat/terraform-modules`, `feat/cicd-codedeploy`) with descriptive commits.<br>

<br>• Comprehensive `README.md` with architecture diagram, setup commands, and runbooks. |
| **9. Demonstration & Viva (7)** | CO1–CO5 | • `docs/viva-runbook.md` covering SAA-C03 trade-off answers (e.g., *Why SQS visibility heartbeat during FFmpeg transcodes? Why Queue Depth scaling over CPU? Why Gateway Endpoints over NAT? How does CodeDeploy Blue/Green shift ALB target groups?*). |

---

## 5. Repository Layout & Cloud-Native Build Phases

```text
prism/
├── PLAN.md                         # Locked architecture & Well-Architected justification
├── Makefile                        # test, tf-bootstrap, tf-apply, load-test, destroy
├── services/
│   ├── api/                        # Control plane + Embedded Video Studio & Ops Console
│   │   ├── cmd/server/main.go
│   │   ├── internal/handler/       # /v1/jobs, /v1/metrics, /healthz, embedded UI server
│   │   ├── internal/store/         # DynamoDB & S3 Presigner clients
│   │   ├── web/                    # Embedded HTML/CSS/JS Upload, HLS Player & Telemetry UI
│   │   │   ├── index.html
│   │   │   ├── style.css
│   │   │   └── app.js
│   │   └── Dockerfile              # Multi-stage static Go -> distroless (~15 MB)
│   └── worker/                     # Data plane: SQS poller, visibility heartbeat, FFmpeg HLS/Thumbnail engine
│       ├── cmd/worker/main.go
│       ├── internal/consumer/
│       ├── internal/transcoder/
│       ├── internal/telemetry/
│       └── Dockerfile              # Multi-stage Go + FFmpeg on Alpine (~65 MB)
├── infra/
│   ├── bootstrap/                  # Remote S3 state bucket, DynamoDB lock table, GitHub OIDC
│   ├── modules/
│   │   ├── networking/             # 2-AZ VPC, public subnets, SGs, S3 & DynamoDB Gateway Endpoints
│   │   ├── storage/                # KMS CMK, Raw & Processed S3 buckets (with browser CORS), DynamoDB
│   │   ├── messaging/              # SQS main queue, DLQ (maxReceiveCount=3), S3 event notification
│   │   ├── compute/                # ECR repos, ECS Fargate ARM64 cluster, ALB, Auto Scaling
│   │   ├── cicd/                   # CodeDeploy Blue/Green app & deployment group, IAM roles
│   │   └── observability/          # CloudWatch Dashboard, Alarms, SNS topic, AWS Budget
│   └── environments/
│       ├── dev/                    # dev.tfvars (scale-to-zero min=0, max=6)
│       └── prod/                   # prod.tfvars (min=1, max=10, strict retention)
├── .github/workflows/
│   ├── ci-security.yml             # go test -race, Trivy IaC & image scan, ECR push
│   └── cd-deploy.yml               # Terraform apply + CodeDeploy Blue/Green deployment
├── scripts/
│   ├── load_test.go                # Concurrent Go CLI video uploader for stress tests
│   └── inject_poison_pill.sh       # Corrupt .mp4 uploader to prove DLQ + SNS alarm
└── docs/
    ├── architecture.md
    ├── cost-estimate.md
    └── viva-runbook.md

```

### Build Phases

1. **Phase 1 — Go Services (`services/api` + Embedded Video Console & `services/worker`) + Dockerfiles:** Implement the Go control plane with the embedded upload/HLS player/telemetry UI, the Go video worker (`ffprobe` validation, `720p`/`480p` HLS transcoding, poster/card/storyboard WebP extraction, SQS 20s lease heartbeat), `go test -race` unit tests, and multi-stage ARM64 Dockerfiles.
2. **Phase 2 — Terraform State Bootstrap & Infrastructure Modules (`infra/`):** Provision remote S3/DynamoDB state, GitHub OIDC, S3 browser upload CORS rules, and the 6 modular infrastructure packages in `dev` and `prod`.
3. **Phase 3 — GitHub Actions CI/CD + Trivy + CodeDeploy Blue/Green:** Wire up automated testing, vulnerability gating, ECR image builds, and Blue/Green deployments with CloudWatch auto-rollback.
4. **Phase 4 — Live AWS Load Test, Poison-Pill Chaos Run & Viva Docs:** Execute the burst video uploader and DLQ failure simulation on AWS, capture CloudWatch telemetry, and finalize `docs/`.
