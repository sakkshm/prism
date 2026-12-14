variable "project" {
  description = "Name prefix for every resource."
  type        = string
  default     = "prism"
}

variable "region" {
  description = "Region the whole stack lives in."
  type        = string
  default     = "ap-south-1"
}

variable "github_repo" {
  description = "owner/repo allowed to assume the CI role through OIDC."
  type        = string
  default     = "sakkshm/prism"
}
