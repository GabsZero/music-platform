# recommendation (Python, Lambda container) — not started

Scheduled batch job (EventBridge Scheduler). Reads the data lake, computes
recommendations and writes them to DynamoDB, then publishes `RecommendationsUpdated`.

| Version | Technique | Libraries |
|---|---|---|
| V1 | Playlist co-occurrence | DuckDB / Polars |
| V2 | Content similarity (genre, FMA audio features) | scikit-learn |
| V3 | Collaborative filtering on plays | implicit (ALS) |
| V4 | Hybrid + cold start | — |

Every version is compared offline (precision@k, recall@k, catalog coverage).
Tooling: uv, ruff, pyright, pytest; Pydantic models generated from `contracts/events`.
