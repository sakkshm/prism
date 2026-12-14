variable "project" {
  type = string
}

variable "env" {
  type = string
}

variable "raw_bucket_id" {
  type = string
}

variable "raw_bucket_arn" {
  type = string
}

variable "kms_key_arn" {
  type = string
}

variable "max_receive" {
  description = "Deliveries before a message is moved to the DLQ."
  type        = number
  default     = 3
}

variable "visibility_timeout" {
  description = "Initial invisibility window. The worker extends it every 20s while transcoding."
  type        = number
  default     = 60
}

variable "video_extensions" {
  description = "S3 notification suffixes. Must match the API allowlist."
  type        = list(string)
  default     = [".mp4", ".mov", ".webm", ".mkv"]
}
