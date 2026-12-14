variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "alb_arn_suffix" {
  description = "ALB ARN suffix, as the AWS/ApplicationELB dimensions expect it."
  type        = string
}

variable "api_target_group_arn_suffix" {
  type = string
}

variable "cluster_name" {
  type = string
}

variable "worker_service_name" {
  type = string
}

variable "queue_name" {
  type = string
}

variable "dlq_name" {
  type = string
}

variable "alarm_email" {
  description = "Optional SNS subscriber. Empty means the topic exists with no email; the confirmation link is still clicked by a human."
  type        = string
  default     = ""
}

variable "monthly_budget_usd" {
  description = "Account-wide monthly budget. Cost allocation tags need activation first, so this is not tag-filtered."
  type        = number
  default     = 1
}
