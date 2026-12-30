BINARY := bin/country-search
PKGS   := ./...

.PHONY: help build run test race cover vet fmt check clean

help: ## List the targets
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

build: ## Build the server binary into bin/
	go build -o $(BINARY) ./cmd/server

run: ## Run the server (reads settings from .env)
	go run ./cmd/server

test: ## Run the unit tests
	go test $(PKGS)

race: ## Run the tests with the race detector
	go test -race -count=1 $(PKGS)

cover: ## Run the tests with coverage and open the HTML report
	go test -race -count=1 -coverprofile=coverage.out $(PKGS)
	go tool cover -func=coverage.out | tail -1
	go tool cover -html=coverage.out

vet: ## Run go vet
	go vet $(PKGS)

fmt: ## Format the code
	gofmt -w .

check: vet race ## Run vet and the race-enabled tests (what CI should run)
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed on:"; gofmt -l .; exit 1)

clean: ## Remove build and coverage output
	rm -rf bin coverage.out
