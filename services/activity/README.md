# activity (Rust, Lambda) — not started

Consumes `TrackPlayed` from the `activity-plays` SQS queue (with DLQ).
Idempotent by `eventId` (conditional write), updates sharded play counters
and appends events to the data lake (Parquet in S3).
