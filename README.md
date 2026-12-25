# infergate-lite

A small OpenAI-compatible gateway in Go. It sits in front of local inference
servers ([Ollama](https://ollama.com), [llama.cpp](https://github.com/ggml-org/llama.cpp),
[stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp)),
routes each request by model name, streams tokens as they are generated and
logs one row per request.

Point any OpenAI client at it by changing only the `base_url`.

## Features

- `POST /v1/chat/completions`, `POST /v1/images/generations` and `GET /v1/models`, OpenAI format
- Routing by model name from a YAML config (`llama3.2` → Ollama, `qwen-gguf` → llama.cpp)
- Tool calling passes through: `tools`, `tool_calls` and tool results, streamed or not. The client runs the tools
- Server-Sent Events streaming, flushed per chunk, ending with `data: [DONE]`
- Client disconnect cancels the backend request, so generation stops
- Clear errors in the OpenAI error shape: `404` unknown model, `502` backend down, `504` backend timeout
- Request log in SQLite with TTFT and tokens/sec, written asynchronously; prompts are never stored

## Quick start

```sh
make build
cp config.example.yaml config.yaml     # edit models and backends
./bin/infergate -config config.yaml
```

```sh
curl -N localhost:8080/v1/chat/completions \
  -d '{"model":"llama3.2","stream":true,"messages":[{"role":"user","content":"Count to ten."}]}'
```

```python
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8080/v1", api_key="unused")  # only base_url changes
print(client.chat.completions.create(
    model="llama3.2", messages=[{"role": "user", "content": "Hello"}]
).choices[0].message.content)
```

## Configuration

```yaml
listen: ":8080"          # default
log_db: infergate.db     # SQLite request log (default infergate.db)
log_buffer: 1024         # queued log rows before new ones are dropped (default 1024)

backends:
  ollama:
    kind: ollama         # or llamacpp, sdcpp
    base_url: http://localhost:11434
    timeout: 120s        # default 120s
  llamacpp:
    kind: llamacpp
    base_url: http://localhost:8081

models:                  # public model name -> backend
  llama3.2: {backend: ollama}
  qwen-gguf: {backend: llamacpp}
```

Unknown fields and dangling references are rejected at startup, and all
problems are reported together.

### Images

An `sdcpp` backend is stable-diffusion.cpp's `sd-server`, which serves one image
model per process. To run [Z-Image-Turbo](https://huggingface.co/leejet/Z-Image-Turbo-GGUF),
put these three files in `~/models/z-image-turbo` (or set `SD_MODELS`), then run
`make sd` (set `SD_SERVER` if `sd-server` is elsewhere):

| File | From |
| --- | --- |
| `z_image_turbo-Q4_K.gguf` | `leejet/Z-Image-Turbo-GGUF` |
| `Qwen3-4B-Instruct-2507-Q4_K_M.gguf` | `unsloth/Qwen3-4B-Instruct-2507-GGUF` |
| `ae.safetensors` | `Comfy-Org/Z-Image-Turbo`, `split_files/vae` |

```sh
curl localhost:8080/v1/images/generations \
  -d '{"model":"z-image-turbo","prompt":"a red fox in snow","size":"512x512"}' \
  | jq -r '.data[0].b64_json' | base64 -d > fox.png
```

- `timeout` covers the whole generation, so set it generously.
- A client that disconnects is logged as cancelled, but `sd-server` still
  finishes the image it is working on.
- `/v1/models` adds a `type` field (`chat` or `image`). Using a model on the
  wrong endpoint returns `400 unsupported_model`.

### Timeouts

- `timeout` is the per-request limit on a backend. For non-streaming requests
  it covers the whole call. For streaming requests it only covers the wait for
  the first response headers, so long generations are not cut off.
- The HTTP server sets no `WriteTimeout` for the same reason.

## Errors

| Status | When | `error.code` |
| --- | --- | --- |
| 400 | invalid JSON or missing `model` | `invalid_json`, `missing_model` |
| 400 | model used on the wrong endpoint | `unsupported_model` |
| 404 | model not in the config | `model_not_found` |
| 502 | backend unreachable | `backend_unavailable` |
| 504 | backend did not answer within `timeout` | `backend_timeout` |

Errors a backend returns itself (for example a malformed request) are passed
through unchanged.

## Request log

One row per request to `/v1/chat/completions` or `/v1/images/generations`,
including rejected ones, in the
`requests` table of `log_db`:

| Column | Meaning |
| --- | --- |
| `id` | random 128-bit hex request ID |
| `time_ms` | arrival time, unix milliseconds |
| `model`, `backend` | public model name and backend name (`backend` is empty if the model is unknown) |
| `status` | HTTP status (`499` if the client left before any response) |
| `stream` | 1 for streaming requests |
| `prompt_tokens`, `completion_tokens` | from the backend's `usage`; NULL if unknown |
| `ttft_ms` | time to first generated token (streaming only; NULL otherwise) |
| `total_ms` | total request time |
| `tokens_per_sec` | completion tokens over generation time (total minus TTFT for streams) |
| `cancelled` | 1 if the client went away before the response finished |

```sh
sqlite3 infergate.db "select model, status, ttft_ms, tokens_per_sec from requests order by time_ms desc limit 5"
```

- **Prompts are not logged.** There is no column for prompt or completion text.
- Rows go through a buffered channel to a background writer, so logging never
  slows a response. If the buffer is full a row is dropped and counted (logged
  at shutdown). On shutdown, in-flight requests finish first and the queue is
  flushed.
- For streams the gateway sets `stream_options.include_usage` so the backend
  reports token counts. Clients therefore receive one extra final chunk with a
  `usage` object and empty `choices` before `[DONE]`, as in the OpenAI API.
  A client that disconnects before that chunk is logged with unknown token counts.

## Development

```sh
make check    # gofmt, vet, build, unit tests (-race)
make slt      # service level tests, see below
```

### Service level tests

`slt/` is a separate Go module (the private
[`go.versusclub.in/arena`](https://github.com/shubhamtyagihkt/arena) dependency
stays out of the main module). The tests build the real binary and run it against
**real** Ollama and llama.cpp servers; nothing is faked. Assertions check status,
structure, timing and token counts, never generated text.

Prerequisites:

```sh
export GOPRIVATE=go.versusclub.in                   # and git access to the arena repo
ollama pull qwen2.5:0.5b                            # Ollama must be running
export SLT_LLAMA_GGUF=~/models/qwen2.5-0.5b-instruct-q4_k_m.gguf
export SLT_LLAMA_BIN=/path/to/llama-server          # if not on PATH
export SLT_LLAMA_ARGS="--device none"               # only without a usable GPU
make slt
```

Put the `SLT_*` exports in your shell profile (`~/.zshrc`, `~/.bashrc`) so a bare
`make slt` works in any new shell. They are read from the environment only; no
local paths live in the repo. If `SLT_LLAMA_GGUF` is missing the suite fails
immediately with a message pointing here.

| Variable | Default | |
| --- | --- | --- |
| `SLT_OLLAMA_URL` | `http://localhost:11434` | |
| `SLT_OLLAMA_MODEL` | `qwen2.5:0.5b` | must be pulled |
| `SLT_LLAMA_GGUF` | — | required; the suite starts `llama-server` itself |
| `SLT_LLAMA_BIN` | `llama-server` | |
| `SLT_LLAMA_ARGS` | — | extra `llama-server` flags |
| `SLT_SD_URL` | — | a running `sd-server` (`make sd`); without it image generation is skipped, including in CI |

### CI

Pull requests and `main` run two jobs, both intended as required checks:

- `build`: gofmt, `go vet`, `go build`, `go test -race`
- `slt`: installs Ollama and a pinned llama.cpp build on the runner, caches the
  models, and runs the SLTs. It needs the `ARENA_READ_TOKEN` repository secret
  (read access to the arena repo).
