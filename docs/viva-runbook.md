# Viva runbook

Everything here was run against the live dev stack in ap-south-1 on
2026-12-14. Replace the URL if the ALB is recreated:

```
http://prism-dev-464367049.ap-south-1.elb.amazonaws.com
```

## 1. Ten-minute demo script

1. Open the URL. Point out the live strip: queued, in flight, dead letters,
   workers, plus `rev` and `healthy`.
2. Drop a short mp4 (or click "choose a video"). Narrate: the browser asks
   `POST /v1/jobs` for a presigned PUT, uploads straight to S3, and S3 writes
   the object event into SQS. The API never proxies bytes.
3. Watch the badge go `PENDING -> PROCESSING -> COMPLETED` in about 10 to 15
   seconds for a 6-second clip. The job row shows resolution, duration,
   renditions and transcode time.
4. Click play. The HLS player switches between the 720p and 480p renditions.
   Show the poster, the card and the 3x3 storyboard.
5. Click "burst 15" (or run the CLI below). The workers counter goes from 0 to
   6 and back to 0. This is queue-depth scaling, not CPU scaling.
6. Click "poison pill". After three deliveries the job is `FAILED`, the message
   lands in the DLQ, and the `prism-dev-dlq-depth` alarm goes to `ALARM`.
7. Close on the dashboard and the budget, then say what you would change for
   production (section 6).

CLI equivalents:

```
make load-test API=http://<alb> N=15 C=4
make poison API=http://<alb>
make url
```

Measured on the live run: 15 of 15 jobs completed in 37 seconds, worker peak 6,
peak queue depth returned to 0, transcode average 4.4s, p95 5.2s, DLQ 0.

## 2. Architecture in one paragraph

The browser uploads with a presigned PUT to an S3 raw bucket encrypted with a
customer managed KMS key. An S3 `ObjectCreated` notification for `uploads/*.mp4`
and three other video suffixes publishes to an SQS queue whose policy only
accepts that bucket. Consumers are arm64 Fargate tasks. A worker claims the job
with a conditional DynamoDB write, renews the queue visibility timeout every 20
seconds while ffmpeg runs, writes HLS and WebP outputs to a processed bucket,
marks the job `COMPLETED`, and deletes the message. Worker count is driven by
`ApproximateNumberOfMessagesVisible` from 0 to 6. The API serves the JSON
routes, the embedded console and the media proxy from one Go binary behind an
ALB. CloudWatch holds logs, EMF metrics, three alarms and the dashboard; SNS is
the alert target.

## 3. Why the stack looks like this

**Why presigned uploads instead of an API upload proxy?**
A 512 MB upload through a 0.25 vCPU task would tie up the task and its memory.
The signature is scoped to one key and expires in 15 minutes, so the browser
writes directly to S3 and the API stays small.

**Why S3 to SQS instead of S3 to Lambda?**
S3 notifications can target SQS, SNS or Lambda, not ECS. SQS gives a durable
buffer, retries with `maxReceiveCount`, and a natural autoscaling metric. Lambda
was rejected because transcoding is sustained CPU work and the 15-minute limit
plus 10 GB `/tmp` are the wrong shape for larger inputs.

**Why a visibility heartbeat?**
SQS guarantees at-least-once delivery. A transcode can outlast the 60-second
visibility timeout, and a redelivery would start a second ffmpeg run on the same
job. The worker extends visibility every 20 seconds, and the DynamoDB claim is
conditional so a duplicate that still arrives finds the job already owned. The
claim expression is
`attribute_exists(job_id) AND (status = :pending OR claimed_at < :stale)`.
`stale` is 90 seconds, so a worker that dies mid-job is replaced instead of
blocking the message forever.

**Why queue depth and not CPU target tracking?**
Idle workers sit at 0 percent CPU and busy workers can be CPU-bound below 100
percent while queueing. Queue depth is the actual backlog signal, and Fargate
task count is the thing being scaled. Composite CPU and memory scaling was
rejected as indirect. Cooldowns: 30 seconds out, 120 seconds in.

**Why public subnets with no NAT?**
The tasks need to reach S3, SQS, DynamoDB, ECR, CloudWatch and KMS. S3 and
DynamoDB go through free gateway endpoints. The rest go over public IPs at
$0.005 per hour, and the worker security group has no inbound rules, so there
is no listener to attack. Two NAT gateways would add about $65 per month plus
data processing for a demo that does not need private egress.

**Why DynamoDB and not RDS?**
The access pattern is one item by job ID, a small scan for the console, and
conditional writes for claiming. On-demand DynamoDB has no idle cost and no
connection pool to exhaust when workers burst from 0 to 6. TTL removes jobs
after 7 days for free.

**Why is the UI inside the Go binary?**
It is vanilla HTML, CSS and JavaScript with a vendored hls.js, served by
`//go:embed`. There is no Node build step, no separate S3 and CloudFront
distribution, and no second deploy path. The trade-off is that UI changes ride
the API image; at this size that is cheaper than a second pipeline.

**Why two ffmpeg passes instead of one filter graph?**
Two invocations, one per rendition, are slower but debuggable and easy to
reason about in a viva. A single `filter_complex` with `var_stream_map` is the
optimisation to make later, not the version to debug live. The master playlist
is a few lines of Go.

**Why SSE-KMS on both buckets and the queue?**
The rubric asks for encryption at rest with a customer managed key. The key
policy must allow S3, SQS and CloudWatch Logs service principals or the
notification and log shipping fail with an unhelpful AccessDenied.

**How does blue/green work when it is available?**
Terraform registers a new task definition, then CodeDeploy creates a green task
set behind the second target group, moves a test listener to it, shifts the
production listener's traffic, and rolls back on a deployment failure or a
CloudWatch alarm. The 5xx and unhealthy-host alarms are attached to the
deployment group. The ECS service uses a `CODE_DEPLOY` controller and ignores
`task_definition` and `load_balancer` drift because CodeDeploy owns them after
the first deploy.

**Why is CodeDeploy not in this deployment?**
This AWS account returns `SubscriptionRequiredException` for CodeDeploy in
every region tested, including us-east-1. The module and the deploy path are in
the repo and work in an account with the service, but here the dev tfvars sets
`enable_codedeploy = false`, the ECS service uses the rolling controller, and
`scripts/deploy.sh` falls back to `aws ecs update-service`. Be explicit about
this: `make deploy-crash` will not auto-rollback in this account. Rolling
deploys still start a new task before draining the old one, and the API is
stateless.

**Why HTTP only?**
There is no domain or ACM certificate. The JSON and media routes are demo
endpoints, not authenticated user data. Production would add ACM, HTTPS, auth
and probably WAF.

**Why does the poison pill retry three times?**
Bad input is not special-cased in the worker; it fails and SQS redelivers. That
is deliberate so the DLQ path is visible. A production worker would mark
permanent probe failures as non-retryable and delete the message after one
attempt, keeping the DLQ for infrastructure failures.

## 4. Security answers

- No long-lived AWS keys. GitHub Actions assumes `prism-ci` through OIDC with a
  `repo:sakkshm/prism:*` subject condition (plus GitHub's newer
  `repo:sakkshm@<id>/prism@<id>:*` subject form, which the trust policy
  allows alongside the legacy one).
- Separate roles: ECS execution role for image pull and logs, API task role for
  S3 presign and DynamoDB, worker task role for S3, SQS, DynamoDB, KMS and EMF.
- S3 buckets are private, with public access blocked and SSE-KMS default
  encryption. Uploads are presigned per object.
- The SQS queue policy allows `sqs:SendMessage` only from the raw bucket ARN.
- The worker security group has no ingress. The API group accepts port 80 from
  the ALB only.
- Secrets: none in the repo. The CI role policy denies IAM user and access key
  creation.
- Gaps to state openly: no application authentication, no WAF, no HTTPS, and the
  API can read any key in the processed bucket through the media proxy.

## 5. Failure and reliability answers

- At-least-once delivery, idempotent claim, stale-claim recovery, heartbeat.
- `maxReceiveCount = 3`, then DLQ with 14-day retention and an alarm at depth
  greater than 0.
- Third failed delivery marks the job `FAILED` so the UI does not show a stuck
  `PROCESSING` job.
- API health check is `/healthz`; ALB grace period is 30 seconds.
- Alarms: any 5xx in 60 seconds, any unhealthy host for 2 minutes, any DLQ
  message. SNS is the target; subscribe an email to receive them.
- Raw objects expire after 1 day, processed outputs after 30 days, jobs after 7
  days through DynamoDB TTL.
- Scale-in cooldown is 120 seconds, and the worker gets a 120-second stop
  timeout so ffmpeg can finish or be killed cleanly.
- Known single points: one API task by default (desired 1, not spread across
  AZs), one region, and no multi-AZ database because DynamoDB is regional and
  managed.

## 6. Known gaps and honest answers

| Gap | Answer |
| --- | --- |
| CodeDeploy blue/green not running here | Account-level service block. Module, IAM, target groups and deploy script exist; the dev stack uses ECS rolling deploys. |
| `prod` is not applied | It is parity config only, to stay inside budget. It also has no prod-only hardening yet: same sizes, retention, alarms and no PITR or deletion protection. |
| No authentication | The console is a public demo. Production needs Cognito or an ALB OIDC action plus per-user ownership on jobs. |
| Job listing uses `Scan` | Correct at demo scale with `Limit=50`. At scale add a GSI on `created_at` or move the listing to a query by owner. |
| No CDN | hls.js and media come from the ALB. CloudFront would cut egress cost and latency but adds a distribution and invalidation path. |
| HTTP only | No domain or certificate. |
| Worker max 6 | Fargate vCPU quota is 6 in a fresh account and each worker is 1 vCPU. Raise the quota before raising the maximum. |
| Budget alarms are not a hard cap | AWS Budgets notifies; it does not stop resources. Teardown is manual. |
| Transcode time on tiny clips | About 4 seconds average, dominated by ffmpeg startup and two passes. Larger clips amortise better. |

## 7. Rubric map

| Criterion | Artifact to show | Live proof |
| --- | --- | --- |
| 1. Architecture (8) | `docs/architecture.md`, this file | Drawing plus the running console |
| 2. AWS services (12) | `infra/modules/*` | Upload, transcode, play, job row |
| 3. IaC and automation (10) | Six modules, bootstrap, dev and prod tfvars | `terraform plan` with no changes, `terraform state list` |
| 4. CI/CD and deployment (10) | `.github/workflows/ci-security.yml`, `cd-deploy.yml`, `scripts/deploy.sh`, `infra/modules/cicd` | Green Actions run, immutable SHA tag in ECR, rolling deploy in this account; explain the blue/green path |
| 5. Security (8) | OIDC role, separate task roles, KMS, SGs, gitleaks and Trivy in CI | IAM role pages, bucket encryption, security group rules |
| 6. Monitoring (7) | Dashboard `prism-ops-dev`, three alarms, EMF metrics | Dead-letter drill and the alarm state |
| 7. Cost (3) | `docs/cost-estimate.md`, `prism-dev-monthly` budget, tags | Budget page, `terraform destroy` after the viva |
| 8. Docs and version control (5) | `README.md`, `docs/`, commit history | `git log --oneline` |
| 9. Viva (7) | This runbook | The answers above |

## 8. Useful commands

```
make url
make load-test API=http://<alb> N=15 C=4
make poison API=http://<alb>
make deploy TAG=<short-sha>
make teardown
```

Check state without changing anything:

```
aws ecs describe-services --cluster prism-dev --services api worker \
  --query 'services[].{name:serviceName,desired:desiredCount,running:runningCount}'
aws sqs get-queue-attributes \
  --queue-url $(terraform -chdir=infra/environments/dev output -raw dlq_url) \
  --attribute-names ApproximateNumberOfMessages
aws cloudwatch describe-alarms --alarm-names prism-dev-dlq-depth \
  --query 'MetricAlarms[0].StateValue'
```

## 9. If the demo misbehaves

| Symptom | Check |
| --- | --- |
| 503 from the ALB | `aws ecs describe-services --cluster prism-dev --services api`; if desired is 1 and running is 0, read the API log group `/prism/dev/api` |
| Upload succeeds but job stays `PENDING` | SQS depth and the worker log `/prism/dev/worker`; confirm the object key starts with `uploads/` and ends in a supported suffix |
| Transcode fails on a good file | Worker log has the last 4 KB of ffmpeg stderr; check the file plays locally |
| Workers stay at 6 | Queue not drained, or the scaling policy is still in its 120-second cooldown |
| Alarm did not fire for the poison pill | The drill takes about 3 minutes; the alarm needs one 60-second period after the DLQ receives the message |
| Video does not play | Open the media URL directly; a 403 is an S3 permissions or key mismatch, a 404 is a missing output prefix |
