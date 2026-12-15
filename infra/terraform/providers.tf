terraform {
  required_version = ">= 1.9"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

locals {
  # Empty endpoint = real AWS. Set TF_VAR_localstack_endpoint to target LocalStack.
  is_local = var.localstack_endpoint != ""
  name     = "${var.project}-${var.environment}"
}

provider "aws" {
  region = var.region

  access_key                  = local.is_local ? "test" : null
  secret_key                  = local.is_local ? "test" : null
  skip_credentials_validation = local.is_local
  skip_metadata_api_check     = local.is_local
  skip_requesting_account_id  = local.is_local
  s3_use_path_style           = local.is_local

  dynamic "endpoints" {
    for_each = local.is_local ? [var.localstack_endpoint] : []
    content {
      dynamodb    = endpoints.value
      eventbridge = endpoints.value
      iam         = endpoints.value
      lambda      = endpoints.value
      s3          = endpoints.value
      scheduler   = endpoints.value
      sqs         = endpoints.value
      sts         = endpoints.value
    }
  }

  default_tags {
    tags = {
      project     = var.project
      environment = var.environment
      managed_by  = "terraform"
    }
  }
}
