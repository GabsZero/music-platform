# 3. Event contracts in JSON Schema, documented with AsyncAPI

Status: accepted · 2026-12-15

## Context
Producers and consumers are written in different languages. A field renamed in
Go must not silently break a Rust consumer.

## Decision
- `contracts/events/` is the single source of truth. Each event is a JSON Schema
  (draft 2020-12) that extends a common envelope.
- Payloads are JSON, not Protobuf: EventBridge rules filter on JSON fields.
- The envelope carries `eventId` (idempotency), `version` (evolution) and
  `traceparent` (tracing across queues and buses).
- Types are generated from the schemas per language when a service needs them
  (e.g. `datamodel-code-generator` for Python, `typify` for Rust).
- CI validates the schemas and their example payloads (`make contracts`).
- Breaking changes create a new version (`track-played.v2`); consumers accept both
  during migration.

## Consequences
- Adding an event means writing its schema and an example before any code.
