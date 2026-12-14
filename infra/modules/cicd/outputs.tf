output "app_name" {
  value = aws_codedeploy_app.api.name
}

output "deployment_group_name" {
  value = aws_codedeploy_deployment_group.api.deployment_group_name
}
