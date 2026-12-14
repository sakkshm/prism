variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "vpc_cidr" {
  type    = string
  default = "10.42.0.0/16"
}

variable "az_count" {
  description = "Two AZs is the multi-AZ minimum; each gets one public subnet."
  type        = number
  default     = 2
}
