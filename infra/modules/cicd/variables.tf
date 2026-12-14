variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "cluster_name" {
  type = string
}

variable "api_service_name" {
  type = string
}

variable "api_target_group_name" {
  description = "Blue target group, the one the production listener forwards to."
  type        = string
}

variable "api_target_group_green_name" {
  type = string
}

variable "prod_listener_arn" {
  type = string
}

variable "test_listener_arn" {
  type = string
}

variable "alarm_names" {
  description = "CloudWatch alarm names that stop the deployment and trigger a rollback."
  type        = list(string)
}
