resource "aws_cloudwatch_event_bus" "music" {
  name = local.name
}

# --- TrackPlayed -> activity queue (consumed by the Rust activity service) ---

resource "aws_sqs_queue" "activity_plays_dlq" {
  name                      = "${local.name}-activity-plays-dlq"
  message_retention_seconds = 1209600 # 14 days
}

resource "aws_sqs_queue" "activity_plays" {
  name                       = "${local.name}-activity-plays"
  visibility_timeout_seconds = 60

  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.activity_plays_dlq.arn
    maxReceiveCount     = 5
  })
}

resource "aws_cloudwatch_event_rule" "track_played" {
  name           = "${local.name}-track-played"
  event_bus_name = aws_cloudwatch_event_bus.music.name

  event_pattern = jsonencode({
    source        = ["music.playback"]
    "detail-type" = ["TrackPlayed"]
  })
}

resource "aws_cloudwatch_event_target" "track_played_to_activity" {
  rule           = aws_cloudwatch_event_rule.track_played.name
  event_bus_name = aws_cloudwatch_event_bus.music.name
  arn            = aws_sqs_queue.activity_plays.arn
}

resource "aws_sqs_queue_policy" "activity_plays_from_eventbridge" {
  queue_url = aws_sqs_queue.activity_plays.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "events.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.activity_plays.arn
      Condition = { ArnEquals = { "aws:SourceArn" = aws_cloudwatch_event_rule.track_played.arn } }
    }]
  })
}
