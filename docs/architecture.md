# Architecture

`prism` is an asynchronous video pipeline on AWS in `ap-south-1`. A browser or
CLI uploads directly to S3, S3 queues the object with SQS, and arm64 Fargate
workers transcode it to adaptive HLS and extract three WebP images. The same
Go binary that serves the JSON API also serves the operations console and
proxies rendered media, so there is no separate web hosting tier.

## Topology

```mermaid
flowchart TB
    user["Browser: console, upload, HLS player"]
    lt["scripts/loadtest"]

    subgraph aws["AWS ap-south-1"]
        subgraph vpc["VPC 10.42.0.0/16, 2 AZs, public subnets, no NAT"]
            alb["Application Load Balancer :80<br/>blue and green target groups"]
            api["ECS Fargate API<br/>0.25 vCPU / 512 MB, desired 1"]
            worker["ECS Fargate workers<br/>1 vCPU / 2 GB, 0 to 6"]
            endpoints["Gateway endpoints<br/>S3 and DynamoDB"]
        end

        raw[("S3 raw uploads<br/>1 day lifecycle")]
        out[("S3 processed outputs<br/>30 day lifecycle")]
        queue[["SQS prism-jobs-dev<br/>visibility 60s"]]
        dlq[["SQS prism-dlq-dev<br/>retention 14 days"]]
        table[("DynamoDB prism-jobs-dev<br/>TTL 7 days")]
        kms["KMS customer managed key"]
        cw["CloudWatch<br/>logs, EMF metrics, alarms, dashboard"]
        sns["SNS alerts"]
        ecr["ECR images"]
        cd["CodeDeploy application"]
    end

    user -->|"POST /v1/jobs"| alb
    lt -->|"POST /v1/jobs"| alb
    user -->|"presigned PUT"| raw
    alb --> api
    api -->|"presign, job read"| raw
    api --> table
    api -->|"queue and task counts"| queue
    api -->|"media proxy"| out
    raw -->|"ObjectCreated"| queue
    queue -->|"long poll, max 10"| worker
    worker -->|"claim, complete"| table
    worker -->|"download raw"| raw
    worker -->|"HLS and WebP"| out
    queue -->|"after 3 receives"| dlq
    dlq -->|"depth > 0"| cw
    worker --> cw
    api --> cw
    cw --> sns
    kms -.- raw
    kms -.- out
    kms -.- queue
    kms -.- table
    ecr --> api
    ecr --> worker
    cd -->|"shift listener traffic"| alb
```

## Upload and transcode path

1. `POST /v1/jobs` validates `filename` against the extension allowlist
   (`.mp4`, `.mov`, `.webm`, `.mkv`) and `size_bytes` against the 512 MB limit.
   The API presigns an S3 PUT for `uploads/{job_id}/{filename}` before it writes
   the item, so a failed presign cannot leave an unreachable job.
2. The browser PUTs the file straight to the raw bucket with the signed content
   type. The API never buffers the video.
3. The raw bucket's `s3:ObjectCreated:*` notification, filtered to the
   `uploads/` prefix and the four video suffixes, sends a message to
   `prism-jobs-dev`.
4. A worker long-polls up to 10 messages at a time. For each message it:
   - claims the job with a conditional DynamoDB update (`PENDING` to
     `PROCESSING`, or a `PROCESSING` claim older than 90 seconds, which covers a
     worker that died mid-job);
   - starts a heartbeat that calls `ChangeMessageVisibility` and `Touch` every
     20 seconds, renewing the 60 second visibility window for the length of the
     transcode;
   - downloads the object to ephemeral disk, probes it with `ffprobe`, and
     rejects a file with no video stream;
   - runs two sequential x264 passes (720p at CRF 21 / 2800k maxrate, 480p at
     CRF 22 / 1400k maxrate) producing 6 second HLS segments and one
     `index.m3u8` per rendition;
   - writes `master.m3u8` itself, then extracts `thumb_poster.webp` (1280x720 at
     20 percent of the duration), `thumb_sm.webp` (320x180) and a 3x3
     `storyboard.webp` contact sheet;
   - uploads the output directory to `outputs/{job_id}/`, writes the result to
     DynamoDB (`COMPLETED`, duration, resolution, renditions, transcode time)
     and deletes the SQS message.
5. The console polls `GET /v1/jobs` and `GET /v1/metrics`. Finished media is
   fetched through `GET /v1/jobs/{id}/media/{path}`, which streams from the
   processed bucket; the HLS playlist and segments are same-origin, so hls.js
   needs no CORS on the output bucket.

## Job state machine

```mermaid
stateDiagram-v2
    [*] --> PENDING: record created before the presigned PUT
    PENDING --> PROCESSING: conditional claim
    PROCESSING --> PROCESSING: heartbeat Touch every 20s
    PROCESSING --> COMPLETED: outputs uploaded, result written
    PROCESSING --> PROCESSING: duplicate delivery, message deleted
    PROCESSING --> FAILED: third failed delivery
    PENDING --> FAILED: third failed delivery
    COMPLETED --> [*]: expires after 7 days
    FAILED --> [*]: expires after 7 days
```

The claim condition is:

```
attribute_exists(job_id) AND
(#status = :pending OR (#status = :processing AND claimed_at < :stale))
```

Two workers can receive the same message, but only one update succeeds. A
duplicate whose job is already `COMPLETED` is dropped and its message deleted.
The job is marked `FAILED` on the third failed delivery and the message is left
on the queue, so SQS moves it to the dead-letter queue. There is no silent
retry loop: `maxReceiveCount` is 3.

## Failure and alarm path

| Failure | Handling |
| --- | --- |
| Corrupt or non-video file | `ffprobe` rejects it, 3 receives, `FAILED`, DLQ, alarm |
| Worker killed mid-transcode | visibility expires, redelivery finds the 90 second stale claim and takes over |
| API task unhealthy | ALB health check fails, target removed; `api-unhealthy` alarm after 2 minutes |
| API serves 5xx | `api-5xx` alarm after one minute; CodeDeploy rollback when it fires during a deployment |
| Queue backs up | target tracking adds tasks, one visible message per task, up to 6 |
| S3 or DynamoDB call throttled | worker returns the message; normal SQS backoff redelivers it |

Alarms publish to one SNS topic. Email is optional (`alarm_email`); the alarm
state is visible without a subscriber.

## Scaling

`module.compute` creates an Application Auto Scaling target on the worker
service with `min 0`, `max 6`. The policy is target tracking on `AWS/SQS
ApproximateNumberOfMessagesVisible` from the main queue, target value 1:

- scale out cooldown 30 seconds, so a burst reaches 2, then 6 tasks quickly;
- scale in cooldown 120 seconds, so a short gap does not thrash tasks;
- the API is outside autoscaling: one 0.25 vCPU task handles presigning and
  media proxying for this workload.

Why queue depth and not CPU: an idle worker uses no CPU, and CPU lags a burst
by a minute or more. Queue depth is the work that has not started yet, which is
exactly what should drive task count, and it reaches zero when the queue is
empty.

## Deployment

The API service uses the `CODE_DEPLOY` controller where the account allows it.
Terraform registers a new task definition, and `scripts/deploy.sh` submits a
CodeDeploy deployment with an inline `AppSpecContent` revision. CodeDeploy
starts a green task set behind the test listener (`:8080`, reachable only from
inside the ALB security group), waits for health, moves the production listener,
and terminates blue after five minutes.

The deployment group rolls back on `DEPLOYMENT_FAILURE` and
`DEPLOYMENT_STOP_ON_ALARM`, with the `api-5xx` and `api-unhealthy` alarm names
attached. The worker rolls through plain Terraform, because workers have no
inbound traffic to shift.

This AWS account rejects CodeDeploy with `SubscriptionRequiredException` in
every region tested. `dev.tfvars` therefore sets `enable_codedeploy = false`,
the service uses the ECS rolling controller, and `scripts/deploy.sh` falls back
to `aws ecs update-service --force-new-deployment`. The blue/green module stays
in the repo and is used by accounts that have CodeDeploy. In this account there
is no automatic rollback on a bad revision; the alarms still fire.

GitHub Actions builds both images for `linux/arm64`, tags them with the first 12
characters of the commit SHA, scans them with Trivy, pushes to ECR, then assumes
the CI role through OIDC and runs the same deploy script. No AWS keys are
stored.

## Storage layout

```
s3://prism-raw-<account>-dev/
    uploads/{job_id}/{filename}        raw upload, expires after 1 day
s3://prism-processed-<account>-dev/
    outputs/{job_id}/master.m3u8
    outputs/{job_id}/720p/index.m3u8
    outputs/{job_id}/720p/seg_001.ts
    outputs/{job_id}/480p/index.m3u8
    outputs/{job_id}/480p/seg_001.ts
    outputs/{job_id}/thumb_poster.webp
    outputs/{job_id}/thumb_sm.webp
    outputs/{job_id}/storyboard.webp
```

Both buckets block public access and default to SSE-KMS with one customer
managed key. The raw bucket also aborts incomplete multipart uploads after one
day. DynamoDB items carry `expires_at` (7 days) and TTL removes them; the
`COMPLETED` outputs stay for 30 days.

## Security boundaries

- Only the ALB `:80` listener is public. The API security group accepts `:8080`
  from the ALB only, and the worker security group has no ingress at all.
- Tasks sit in public subnets with a public IP for egress, but S3 and DynamoDB
  traffic goes through gateway endpoints. There is no NAT gateway, so there is
  no $0.045/hour charge and no managed NAT to configure.
- Buckets are encrypted with a customer managed KMS key whose policy names the
  `s3.amazonaws.com` and `sqs.amazonaws.com` service principals, so S3 can
  write notifications to the encrypted queue.
- Each service has its own IAM role: the API can presign, read the job table,
  read queue/task counts and serve media; the worker can consume the main
  queue, read `uploads/*`, write `outputs/*`, update the table and read the DLQ
  depth. Neither role can create IAM users or access keys.
- The GitHub OIDC trust is scoped to the repository; the CI role denies IAM
  user, access key and account-level changes.
- Uploads are validated twice: extension and size in the API, actual container
  and video stream in the worker.

## Limits and trade-offs

| Choice | Limit | Why it is acceptable here |
| --- | --- | --- |
| Public subnets with public IPs | No private egress isolation | Avoids NAT cost; S3/DynamoDB use gateway endpoints, worker has no ingress |
| HTTP only | No TLS or custom domain | No certificate or domain is provisioned; demo URL is the ALB DNS name |
| 6 worker task cap | Long bursts queue instead of scaling further | Fargate vCPU quota in a fresh account is 6; SQS absorbs the wait |
| Single API task | API restart is a short outage | A rolling deploy starts the new task before draining the old one; blue/green keeps the old task set serving until health passes |
| No CDN | Media egress comes from the ALB | Console traffic is small; S3 to Fargate stays inside the region |
