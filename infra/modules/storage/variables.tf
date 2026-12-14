variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "raw_expiry_days" {
  description = "Uploads are only needed while a job is queued."
  type        = number
  default     = 1
}

variable "output_expiry_days" {
  description = "Keep finished renditions long enough for a demo, then expire."
  type        = number
  default     = 30
}
