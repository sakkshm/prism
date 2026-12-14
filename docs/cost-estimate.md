# Cost estimate

All prices are USD for **ap-south-1 (Mumbai)**, read from the AWS Price List API
on 2026-12-11. Taxes, credits and free-tier allowances are excluded. These are
estimates for planning, not a bill. The figures match the resources the Terraform
in `infra/` actually creates: no NAT gateway, no CloudFront, no RDS, no
CodeDeploy (blocked in this account, and CodeDeploy has no separate charge).

## Unit prices used

| Item | Price |
| --- | --- |
| Fargate ARM64 vCPU | $0.02383 per vCPU-hour |
| Fargate ARM64 memory | $0.00261 per GB-hour |
| Application Load Balancer | $0.0239 per hour |
| ALB LCU | $0.008 per LCU-hour |
| Public IPv4 address | $0.005 per hour |
| S3 Standard storage | $0.025 per GB-month |
| DynamoDB on-demand write | $0.71 per million WRU |
| DynamoDB on-demand read | $0.1425 per million RRU |
| SQS standard requests | $0.40 per million after the first 1 million |
| CloudWatch Logs ingestion | $0.67 per GB |
| KMS customer managed key | $1.00 per key-month |
| ECR storage | $0.10 per GB-month |
| Internet egress | $0.1093 per GB |

Task shapes: API 0.25 vCPU / 0.5 GB; worker 1 vCPU / 2 GB. That makes the API
$0.0073 per hour and a worker $0.0291 per hour.

## Cost of leaving the stack idle

730 hours per month, API desired count 1, workers at 0.

| Line | Monthly |
| --- | --- |
| ALB hourly | $17.45 |
| Public IPv4, 3 addresses (ALB counts as 2, plus the API task) | $10.95 |
| API Fargate, 1 task running all month | $5.30 |
| KMS key | $1.00 |
| ALB LCU with health checks only | $0.05 |
| ECR, about 20 MB of images | $0.02 |
| S3, a few objects | $0.01 |
| CloudWatch, SNS, SQS, DynamoDB at zero traffic | about $0.00 |
| **Total with the API up** | **$34.78** |
| **Total with the API service scaled to 0** | **$25.83** |

The ALB and its public IPv4 addresses are roughly 80 percent of the idle bill.
That is the price of keeping a clickable URL; the database, queue and storage
cost effectively nothing when idle.

## Cost of a 6-hour demo session

One API task, 15 uploaded clips from the load test, workers bursting to the
maximum of 6 and draining, no significant download traffic.

| Line | 6 hours |
| --- | --- |
| ALB hourly | $0.143 |
| Public IPv4, 3 addresses | $0.090 |
| API Fargate | $0.044 |
| ALB LCU during uploads and polling | $0.048 |
| Workers, burst then scale to 0 | $0.030 |
| S3 requests and short-lived objects | $0.010 |
| DynamoDB reads and writes | $0.010 |
| CloudWatch Logs and EMF metrics | $0.020 |
| KMS, ECR and SQS | $0.015 |
| **Typical total** | **about $0.42** |

If the workers stay pinned at 6 tasks for a full hour, add about $0.17. If the
demo also streams a few hundred MB of HLS video to a browser, add about
$0.11 per GB of egress. A pessimistic session is still under $1.

## Marginal cost per video

Excluding the fixed ALB and API hours, which are already running:

| Item | 1,000 videos |
| --- | --- |
| Fargate, 10 seconds of worker time each | $0.08 |
| S3 storage, requests and lifecycle churn | $0.05 |
| DynamoDB, SQS and CloudWatch | $0.03 |
| **Processing total** | **about $0.16** |
| Playback egress | $0.11 per GB delivered |

Transcoding is cheap at this scale; delivery bandwidth is the line that grows
with viewers.

## What would change the total

- A NAT gateway would add $0.045 per hour ($32.85 per month) per AZ plus data
  processing. The stack avoids it with public subnets, gateway endpoints and no
  inbound worker rules.
- HTTPS with ACM is free, but a custom domain and hosted zone are not.
- Longer S3 or DynamoDB retention adds storage cost, not compute cost.
- Raising the worker maximum above 6 raises only burst cost, not idle cost.
- The `prism-dev-monthly` AWS Budget is set to $1.00 with an 80 percent actual
  notification. It exists to catch a forgotten stack, not to cap spend.

## Hygiene

`make teardown` (or `terraform destroy`) removes everything that bills,
including the ALB and its IPv4 addresses. The only resources left behind are the
versioned Terraform state bucket and lock table from bootstrap; they cost cents
per month and are what make a rebuild repeatable. `make destroy` is destructive
and only runs on an explicit request.
