output "cluster_name" {
  value = aws_ecs_cluster.main.name
}

output "api_service_name" {
  value = aws_ecs_service.api.name
}

output "worker_service_name" {
  value = aws_ecs_service.worker.name
}

output "alb_dns_name" {
  value = aws_lb.main.dns_name
}

output "alb_zone_id" {
  value = aws_lb.main.zone_id
}

output "alb_arn_suffix" {
  value = aws_lb.main.arn_suffix
}

output "api_repository_url" {
  value = aws_ecr_repository.api.repository_url
}

output "worker_repository_url" {
  value = aws_ecr_repository.worker.repository_url
}

output "api_target_group_arn" {
  value = aws_lb_target_group.api_blue.arn
}

output "api_target_group_arn_suffix" {
  value = aws_lb_target_group.api_blue.arn_suffix
}

output "api_task_definition_arn" {
  value = aws_ecs_task_definition.api.arn
}

output "api_target_group_name" {
  value = aws_lb_target_group.api_blue.name
}

output "api_target_group_green_name" {
  value = aws_lb_target_group.api_green.name
}

output "prod_listener_arn" {
  value = aws_lb_listener.http.arn
}

output "test_listener_arn" {
  value = aws_lb_listener.test.arn
}

output "api_log_group" {
  value = aws_cloudwatch_log_group.api.name
}

output "worker_log_group" {
  value = aws_cloudwatch_log_group.worker.name
}
