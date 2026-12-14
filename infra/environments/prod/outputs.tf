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

output "alb_url" {
  value = "http://${module.compute.alb_dns_name}"
}

output "cluster_name" {
  value = module.compute.cluster_name
}

output "api_service_name" {
  value = module.compute.api_service_name
}

output "worker_service_name" {
  value = module.compute.worker_service_name
}

output "api_repository_url" {
  value = module.compute.api_repository_url
}

output "worker_repository_url" {
  value = module.compute.worker_repository_url
}

output "api_target_group_name" {
  value = module.compute.api_target_group_name
}

output "api_target_group_green_name" {
  value = module.compute.api_target_group_green_name
}

output "prod_listener_arn" {
  value = module.compute.prod_listener_arn
}

output "test_listener_arn" {
  value = module.compute.test_listener_arn
}

output "api_task_definition_arn" {
  value = module.compute.api_task_definition_arn
}

output "dashboard_name" {
  value = module.observability.dashboard_name
}

output "alerts_topic_arn" {
  value = module.observability.alerts_topic_arn
}

output "codedeploy_app_name" {
  value = try(module.cicd[0].app_name, "")
}

output "codedeploy_deployment_group_name" {
  value = try(module.cicd[0].deployment_group_name, "")
}
