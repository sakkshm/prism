variable "project" {
  type    = string
  default = "prism"
}

variable "env" {
  type = string
}

variable "region" {
  type    = string
  default = "ap-south-1"
}

variable "owner" {
  description = "Shown on every tag so the billing owner is obvious."
  type        = string
}

variable "vpc_cidr" {
  type    = string
  default = "10.42.0.0/16"
}

variable "az_count" {
  type    = number
  default = 2
}

variable "api_image_tag" {
  description = "API image tag applied by Terraform. CI passes the commit sha."
  type        = string
  default     = "latest"
}

variable "worker_image_tag" {
  type    = string
  default = "latest"
}

variable "alarm_email" {
  description = "Optional email for CloudWatch and Budget alerts. AWS sends one confirmation link."
  type        = string
  default     = ""
}

variable "worker_desired" {
  description = "Dev keeps one worker warm so the demo never waits on scale-from-zero."
  type        = number
  default     = 1
}

variable "worker_min" {
  description = "Autoscaling floor. 1 in dev for demo responsiveness; prod uses the module default 0."
  type        = number
  default     = 1
}

variable "simulate_crash" {
  description = "Break /healthz on purpose to prove CodeDeploy rollback. Never leave this true."
  type        = bool
  default     = false
}

variable "enable_codedeploy" {
  description = "Use the CodeDeploy blue/green controller. Turn off when the account cannot use CodeDeploy."
  type        = bool
  default     = true
}
