# Raw bucket -> SQS main queue -> DLQ. The bucket notification is the only
# producer; the worker is the only consumer and is added to the queue policy in
# the compute module.

resource "aws_sqs_queue" "dlq" {
  name                              = "${var.project}-dlq-${var.env}"
  message_retention_seconds         = 1209600 # 14 days, the maximum
  kms_master_key_id                 = var.kms_key_arn
  kms_data_key_reuse_period_seconds = 300

  tags = { Name = "${var.project}-dlq-${var.env}" }
}

resource "aws_sqs_queue" "main" {
  name                              = "${var.project}-jobs-${var.env}"
  visibility_timeout_seconds        = var.visibility_timeout
  message_retention_seconds         = 345600 # 4 days
  kms_master_key_id                 = var.kms_key_arn
  kms_data_key_reuse_period_seconds = 300

  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.dlq.arn
    maxReceiveCount     = var.max_receive
  })

  tags = { Name = "${var.project}-jobs-${var.env}" }
}

# Only the raw bucket may publish, and only through the S3 service principal.
data "aws_iam_policy_document" "queue" {
  statement {
    sid       = "AllowRawBucketNotifications"
    effect    = "Allow"
    actions   = ["sqs:SendMessage"]
    resources = [aws_sqs_queue.main.arn]

    principals {
      type        = "Service"
      identifiers = ["s3.amazonaws.com"]
    }

    condition {
      test     = "ArnEquals"
      variable = "aws:SourceArn"
      values   = [var.raw_bucket_arn]
    }
  }
}

resource "aws_sqs_queue_policy" "main" {
  queue_url = aws_sqs_queue.main.id
  policy    = data.aws_iam_policy_document.queue.json
}

resource "aws_s3_bucket_notification" "raw" {
  bucket = var.raw_bucket_id

  dynamic "queue" {
    for_each = toset(var.video_extensions)

    content {
      id            = "video${replace(queue.value, ".", "-")}"
      queue_arn     = aws_sqs_queue.main.arn
      events        = ["s3:ObjectCreated:*"]
      filter_prefix = "uploads/"
      filter_suffix = queue.value
    }
  }

  # The queue policy has to exist before S3 validates the destination.
  depends_on = [aws_sqs_queue_policy.main]
}
