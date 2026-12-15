# ingestion (Rust, Lambda) — not started

Triggered by `Object Created` on the uploads bucket (S3 → EventBridge).
Decodes audio (symphonia), extracts metadata, generates the waveform, transcodes
(MP3/AAC first, HLS later) and publishes `TrackTranscoded`.
Build with `cargo-lambda`, runtime `provided.al2023`.
