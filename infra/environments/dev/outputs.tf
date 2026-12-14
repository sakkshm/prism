output "vpc_id" {
  value = module.networking.vpc_id
}

output "public_subnet_ids" {
  value = module.networking.public_subnet_ids
}

output "raw_bucket" {
  value = module.storage.raw_bucket_id
}

output "processed_bucket" {
  value = module.storage.processed_bucket_id
}

output "jobs_table" {
  value = module.storage.jobs_table_name
}

output "kms_key_arn" {
  value = module.storage.kms_key_arn
}

output "queue_url" {
  value = module.messaging.queue_url
}

output "queue_arn" {
  value = module.messaging.queue_arn
}

output "dlq_url" {
  value = module.messaging.dlq_url
}

output "dlq_arn" {
  value = module.messaging.dlq_arn
}
