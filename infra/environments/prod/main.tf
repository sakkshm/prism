# Same modules as ../dev/main.tf on purpose: prod differs only by values in
# prod.tfvars and by its state key (prod/terraform.tfstate). Keep the two files
# in sync; nothing here is applied unless someone runs make with TF_ENV=prod.

terraform {
  required_version = ">= 1.9"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }

  backend "s3" {}
}

provider "aws" {
  region = var.region

  default_tags {
    tags = {
      Project     = var.project
      Environment = var.env
      Owner       = var.owner
      ManagedBy   = "terraform"
    }
  }
}

module "networking" {
  source = "../../modules/networking"

  project  = var.project
  env      = var.env
  vpc_cidr = var.vpc_cidr
  az_count = var.az_count
}

module "storage" {
  source = "../../modules/storage"

  project = var.project
  env     = var.env
}

module "messaging" {
  source = "../../modules/messaging"

  project        = var.project
  env            = var.env
  raw_bucket_id  = module.storage.raw_bucket_id
  raw_bucket_arn = module.storage.raw_bucket_arn
  kms_key_arn    = module.storage.kms_key_arn
}

module "compute" {
  source = "../../modules/compute"

  project = var.project
  env     = var.env

  vpc_id                   = module.networking.vpc_id
  public_subnet_ids        = module.networking.public_subnet_ids
  alb_security_group_id    = module.networking.alb_security_group_id
  api_security_group_id    = module.networking.api_security_group_id
  worker_security_group_id = module.networking.worker_security_group_id

  raw_bucket           = module.storage.raw_bucket_id
  raw_bucket_arn       = module.storage.raw_bucket_arn
  processed_bucket     = module.storage.processed_bucket_id
  processed_bucket_arn = module.storage.processed_bucket_arn

  jobs_table_name = module.storage.jobs_table_name
  jobs_table_arn  = module.storage.jobs_table_arn

  queue_arn  = module.messaging.queue_arn
  queue_url  = module.messaging.queue_url
  queue_name = module.messaging.queue_name
  dlq_arn    = module.messaging.dlq_arn
  dlq_url    = module.messaging.dlq_url

  kms_key_arn = module.storage.kms_key_arn

  api_image_tag    = var.api_image_tag
  worker_image_tag = var.worker_image_tag
}
