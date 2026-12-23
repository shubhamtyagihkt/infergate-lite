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
