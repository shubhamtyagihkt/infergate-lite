.PHONY: build vet fmt test check
build:
	go build -o bin/infergate ./cmd/infergate
vet:
	go vet ./...
fmt:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
test:
	go test -race -count=1 ./...
check: fmt vet build test

# Service level tests: need a running Ollama with SLT_OLLAMA_MODEL pulled
# (default qwen2.5:0.5b) and GOPRIVATE=go.versusclub.in.
.PHONY: slt
slt:
	cd slt && go test -count=1 ./...
