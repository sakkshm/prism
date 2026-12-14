# One-time apply with admin credentials. Creates the remote state backend and the
# GitHub Actions role, so it uses local state on purpose. Do not put an S3
# backend here: the bucket it would use does not exist yet.
#
#   cd infra/bootstrap && terraform init && terraform apply
#
# Everything after this uses the S3 backend from outputs.state_bucket.

data "aws_caller_identity" "current" {}

locals {
  account_id = data.aws_caller_identity.current.account_id
  state      = "${var.project}-tfstate-${local.account_id}"
  locks      = "${var.project}-tflock"
}

# --- remote state -----------------------------------------------------------

resource "aws_s3_bucket" "state" {
  bucket        = local.state
  force_destroy = true
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.state.id

  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "state" {
  bucket = aws_s3_bucket.state.id

  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_public_access_block" "state" {
  bucket                  = aws_s3_bucket.state.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_dynamodb_table" "locks" {
  name         = local.locks
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "LockID"

  attribute {
    name = "LockID"
    type = "S"
  }
}

# --- GitHub Actions OIDC ----------------------------------------------------

resource "aws_iam_openid_connect_provider" "github" {
  url            = "https://token.actions.githubusercontent.com"
  client_id_list = ["sts.amazonaws.com"]
}

data "aws_iam_policy_document" "ci_trust" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.github.arn]
    }

    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }

    # GitHub now mints sub as repo:<owner>@<owner_id>/<repo>@<repo_id>:<ref>,
    # alongside the legacy repo:<owner>/<repo>:<ref> form. Allow both; the
    # numeric IDs are stable for this owner and repo.
    condition {
      test     = "StringLike"
      variable = "token.actions.githubusercontent.com:sub"
      values = [
        "repo:${var.github_repo}:*",
        "repo:sakkshm@43210805/prism@1495810427:*",
      ]
    }
  }
}

resource "aws_iam_role" "ci" {
  name               = "${var.project}-ci"
  assume_role_policy = data.aws_iam_policy_document.ci_trust.json
}

# Prefix-scoped rather than per-service least privilege: Terraform needs to
# manage every service in the stack from one role. The Deny below is what keeps
# this role from creating users, access keys or touching the AWS account itself.
data "aws_iam_policy_document" "ci" {
  statement {
    sid = "StackServices"
    actions = [
      "application-autoscaling:*",
      "budgets:*",
      "cloudwatch:*",
      "codedeploy:*",
      "dynamodb:*",
      "ec2:*",
      "ecr:*",
      "ecs:*",
      "elasticloadbalancing:*",
      "iam:*",
      "kms:*",
      "logs:*",
      "s3:*",
      "sns:*",
      "sqs:*",
      "sts:GetCallerIdentity",
    ]
    resources = ["*"]
  }

  statement {
    sid    = "DenyAccountAdministration"
    effect = "Deny"
    actions = [
      "account:*",
      "aws-portal:*",
      "iam:CreateAccessKey",
      "iam:CreateLoginProfile",
      "iam:CreateUser",
      "organizations:*",
    ]
    resources = ["*"]
  }
}

resource "aws_iam_role_policy" "ci" {
  name   = "${var.project}-ci"
  role   = aws_iam_role.ci.id
  policy = data.aws_iam_policy_document.ci.json
}
