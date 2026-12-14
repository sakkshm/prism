output "alerts_topic_arn" {
  value = aws_sns_topic.alerts.arn
}

output "dlq_alarm_name" {
  value = aws_cloudwatch_metric_alarm.dlq_depth.alarm_name
}

output "api_5xx_alarm_name" {
  value = aws_cloudwatch_metric_alarm.api_5xx.alarm_name
}

output "unhealthy_hosts_alarm_name" {
  value = aws_cloudwatch_metric_alarm.unhealthy_hosts.alarm_name
}

output "dashboard_name" {
  value = aws_cloudwatch_dashboard.ops.dashboard_name
}
