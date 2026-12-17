COMPOSE := docker compose
# Run as the host user so .terraform/ and the state file are not owned by root.
TF      := $(COMPOSE) run --rm --user $(shell id -u):$(shell id -g) -e HOME=/tmp terraform

.PHONY: help up down infra seed seed-synthetic test contracts load-test stress-test logs

help: ## List targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

up: ## Start LocalStack + Grafana, apply infra, seed data, start services
	$(COMPOSE) up -d --wait localstack lgtm
	$(MAKE) infra seed
	$(COMPOSE) up -d --build catalog playback
	@printf '\n  catalog   http://localhost:8081/tracks/trk_0001\n  playback  POST http://localhost:8082/plays\n  grafana   http://localhost:3000\n\n'

down: ## Stop everything and drop local Terraform state (LocalStack is ephemeral)
	$(COMPOSE) --profile tools down --remove-orphans
	rm -f infra/terraform/terraform.tfstate infra/terraform/terraform.tfstate.backup

infra: ## Apply Terraform against LocalStack
	$(TF) init -input=false
	$(TF) apply -input=false -auto-approve

seed: ## Load sample catalog data into DynamoDB
	$(COMPOSE) exec localstack awslocal dynamodb batch-write-item --request-items file:///seed/catalog.json

SEED_TRACKS ?= 50000
seed-synthetic: ## Write SEED_TRACKS synthetic tracks (default 50000) for realistic load tests
	cd services/catalog && AWS_ENDPOINT_URL=http://localhost:4566 AWS_REGION=us-east-1 \
		AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test go run ./cmd/seedgen -tracks $(SEED_TRACKS)

test: ## Run unit tests
	cd services/catalog && go vet ./... && go test ./...
	cd services/playback && go vet ./... && go test ./...

contracts: ## Validate event schemas and example payloads
	npx -y -p ajv-cli@5 -p ajv-formats@3 ajv validate --spec=draft2020 -c ajv-formats \
		-s contracts/events/track-played.v1.schema.json \
		-r contracts/events/envelope.schema.json \
		-d contracts/events/examples/track-played.v1.json

load-test: ## Check the performance budget: warm-up, then 200 req/s (fails on breach)
	$(COMPOSE) run --rm -e MISS_RATIO -e CATALOG_SIZE -e ZIPF_S k6 run --quiet catalog.js

stress-test: ## Find where the budget breaks: staircase of rates, stops at the first failing step
	-$(COMPOSE) run --rm -e PROFILE=stress -e STRESS_RATES -e STRESS_WARMUP -e MISS_RATIO -e CATALOG_SIZE -e ZIPF_S k6 run --quiet catalog.js

logs: ## Follow service logs
	$(COMPOSE) logs -f catalog playback
