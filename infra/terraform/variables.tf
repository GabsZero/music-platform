variable "project" {
  type    = string
  default = "music-platform"
}

variable "environment" {
  type    = string
  default = "local"
}

variable "region" {
  type    = string
  default = "us-east-1"
}

variable "localstack_endpoint" {
  description = "LocalStack edge URL. Leave empty to deploy to real AWS."
  type        = string
  default     = ""
}
