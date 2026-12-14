terraform {
  required_version = ">= 1.9"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }

  # Bucket, key, region and lock table come from `make tf-init`, which reads
  # them from the bootstrap outputs. That is why this block is empty.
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
