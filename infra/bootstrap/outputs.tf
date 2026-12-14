output "state_bucket" {
  description = "S3 bucket holding Terraform state. Pass to terraform init -backend-config."
  value       = aws_s3_bucket.state.bucket
}

output "lock_table" {
  description = "DynamoDB table used for state locking."
  value       = aws_dynamodb_table.locks.name
}

output "ci_role_arn" {
  description = "Role GitHub Actions assumes through OIDC."
  value       = aws_iam_role.ci.arn
}

output "oidc_provider_arn" {
  value = aws_iam_openid_connect_provider.github.arn
}
