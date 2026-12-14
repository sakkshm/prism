variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "vpc_id" {
  type = string
}

variable "public_subnet_ids" {
  description = "ALB subnets. Tasks get the same public subnets and a public IP."
  type        = list(string)
}

variable "alb_security_group_id" {
  type = string
}

variable "api_security_group_id" {
  type = string
}

variable "worker_security_group_id" {
  type = string
}

variable "raw_bucket" {
  type = string
}

variable "raw_bucket_arn" {
  type = string
}

variable "processed_bucket" {
  type = string
}

variable "processed_bucket_arn" {
  type = string
}

variable "jobs_table_name" {
  type = string
}

variable "jobs_table_arn" {
  type = string
}

variable "queue_arn" {
  type = string
}

variable "queue_url" {
  type = string
}

variable "queue_name" {
  type = string
}

variable "dlq_arn" {
  type = string
}

variable "dlq_url" {
  type = string
}

variable "kms_key_arn" {
  type = string
}

variable "api_image_tag" {
  description = "Image tag deployed by Terraform. CI overrides it; CodeDeploy owns later revisions."
  type        = string
  default     = "latest"
}

variable "worker_image_tag" {
  type    = string
  default = "latest"
}

variable "api_cpu" {
  description = "0.25 vCPU is enough: the API only proxies and presigns."
  type        = number
  default     = 256
}

variable "api_memory" {
  type    = number
  default = 512
}

variable "worker_cpu" {
  description = "1 vCPU runs the two sequential x264 passes."
  type        = number
  default     = 1024
}

variable "worker_memory" {
  type    = number
  default = 2048
}

variable "api_desired" {
  type    = number
  default = 1
}

variable "worker_desired" {
  description = "Start at zero so an idle stack costs nothing; backlog autoscaling starts tasks."
  type        = number
  default     = 0
}

variable "worker_min" {
  type    = number
  default = 0
}

variable "worker_max" {
  description = "Six tasks is the default Fargate vCPU quota (6 vCPU) in a fresh account."
  type        = number
  default     = 6
}

variable "log_retention_days" {
  type    = number
  default = 7
}

variable "simulate_crash" {
  description = "Sets SIMULATE_CRASH on the API task so /healthz returns 500. Used for the CodeDeploy rollback drill."
  type        = bool
  default     = false
}

variable "enable_codedeploy" {
  description = "Blue/green controller. Set false in accounts where CodeDeploy is unavailable; rollouts then use ECS rolling deployments."
  type        = bool
  default     = true
}
