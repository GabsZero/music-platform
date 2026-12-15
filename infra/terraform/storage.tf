# Raw uploads land here; an S3 -> EventBridge notification will start the ingestion pipeline.
resource "aws_s3_bucket" "uploads" {
  bucket        = "${local.name}-uploads"
  force_destroy = local.is_local
}

resource "aws_s3_bucket_notification" "uploads_to_eventbridge" {
  bucket      = aws_s3_bucket.uploads.id
  eventbridge = true
}

# Transcoded audio (MP3/AAC, later HLS segments) served through the CDN.
resource "aws_s3_bucket" "media" {
  bucket        = "${local.name}-media"
  force_destroy = local.is_local
}

# Play/playlist events in Parquet, read by the recommendation job.
resource "aws_s3_bucket" "datalake" {
  bucket        = "${local.name}-datalake"
  force_destroy = local.is_local
}

# Single-table design for the catalog: PK = TRACK#<id> | ARTIST#<id> | ALBUM#<id>.
resource "aws_dynamodb_table" "catalog" {
  name         = "${local.name}-catalog"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "pk"
  range_key    = "sk"

  attribute {
    name = "pk"
    type = "S"
  }

  attribute {
    name = "sk"
    type = "S"
  }
}
