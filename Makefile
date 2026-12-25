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

# Service level tests. They need GOPRIVATE=go.versusclub.in, a running Ollama
# with SLT_OLLAMA_MODEL pulled (default qwen2.5:0.5b), and llama.cpp:
# SLT_LLAMA_GGUF (model file), SLT_LLAMA_BIN (llama-server, if not on PATH) and
# SLT_LLAMA_ARGS (e.g. "--device none" without a GPU). Image generation also
# needs SLT_SD_URL (see `make sd`). See slt/main_test.go.
.PHONY: slt
slt:
	cd slt && go test -count=1 ./...

# Image backend: stable-diffusion.cpp's sd-server with Z-Image-Turbo (see README).
SD_SERVER ?= $(HOME)/stable-diffusion.cpp/build/bin/sd-server
SD_MODELS ?= $(HOME)/models/z-image-turbo
.PHONY: sd
sd:
	$(SD_SERVER) --listen-port 8082 \
		--diffusion-model $(SD_MODELS)/z_image_turbo-Q4_K.gguf \
		--llm $(SD_MODELS)/Qwen3-4B-Instruct-2507-Q4_K_M.gguf \
		--vae $(SD_MODELS)/ae.safetensors \
		--cfg-scale 1.0 --steps 8
