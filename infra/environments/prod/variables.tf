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
  default = "10.43.0.0/16"
}

variable "az_count" {
  type    = number
  default = 2
}
