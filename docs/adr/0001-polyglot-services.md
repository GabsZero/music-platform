# 1. One language per service, chosen for the workload

Status: accepted · 2026-12-15

## Context
The platform is split into independently deployable services. Each can use a
different language, but every extra language adds tooling, CI and
instrumentation cost. A language is only worth that cost if it fits the work.

## Decision
| Service | Language | Reason |
|---|---|---|
| web + BFF | TypeScript (Next.js) | Server rendering and request aggregation close to the UI |
| catalog, playlist, playback | Go | Latency-sensitive read path; predictable GC, small binaries, fast cold start |
| ingestion | Rust | CPU-bound audio decoding and waveform generation; tiny Lambda cold start |
| activity | Rust | High-volume event consumer; low memory per message |
| recommendation | Python | Data/ML ecosystem (DuckDB, Polars, scikit-learn, implicit); runs as batch, off the hot path |

C#/.NET is deliberately left for a later project with a richer domain (ticketing or ledger).

## Consequences
- Contracts must be language-neutral (see ADR 0003).
- Every service must follow the same telemetry conventions (see ADR 0004).
- The Makefile is the single entry point, whatever the language underneath.
