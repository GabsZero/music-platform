# 2. Emulate AWS with LocalStack; keep the infrastructure deployable

Status: accepted · 2026-12-15

## Context
The project targets AWS (Lambda, SQS, EventBridge, S3, DynamoDB) but is a
public portfolio piece: keeping it deployed would cost money for no users.

## Decision
- Run everything locally against LocalStack (pinned image tag).
- Since March 2026 LocalStack requires an auth token; the free Hobby plan is enough.
  Contributors set `LOCALSTACK_AUTH_TOKEN` in `.env`.
- Terraform targets real AWS by default. Setting `localstack_endpoint` switches
  every provider endpoint to LocalStack, so the same code would deploy for real.
- Services use the AWS SDK default chain plus `AWS_ENDPOINT_URL`, with no LocalStack-specific code.

## Consequences
- Running the project needs a free LocalStack account.
- LocalStack state is ephemeral: `make down` drops the Terraform state too.
- Latency numbers measured locally exclude real network and Lambda cold starts.
  ADR 0005 states what is and is not measured.
