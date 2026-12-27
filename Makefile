.DEFAULT_GOAL := help
.PHONY: help setup build test check fmt vet staticcheck noleak

help: ## list the commands
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | sed -E 's/:.*## /\t/' | expand -t 10

setup: ## download the dependencies
	go mod download

build: ## write the program to ./colligo
	go build -o colligo ./cmd/colligo

test: ## run the tests once
	go test -race -timeout 20m ./...

check: fmt vet staticcheck noleak ## run what a pull request must pass
	go test -race -count=2 -timeout 20m ./...

fmt:
	! gofmt -l . | grep .

vet:
	go vet ./...
	GOOS=darwin go vet ./...
	GOOS=windows go vet ./...

staticcheck:
	GOBIN=$(CURDIR)/dist go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
	dist/staticcheck ./...

noleak:
	go build -o dist/noleak ./internal/noleak/cmd/noleak
	go vet -vettool=$(CURDIR)/dist/noleak ./...
