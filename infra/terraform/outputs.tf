output "event_bus_name" {
  value = aws_cloudwatch_event_bus.music.name
}

output "catalog_table" {
  value = aws_dynamodb_table.catalog.name
}

output "activity_plays_queue_url" {
  value = aws_sqs_queue.activity_plays.id
}

output "buckets" {
  value = {
    uploads  = aws_s3_bucket.uploads.bucket
    media    = aws_s3_bucket.media.bucket
    datalake = aws_s3_bucket.datalake.bucket
  }
}
