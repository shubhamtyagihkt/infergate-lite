package slt_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"testing"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

const (
	imagesPath = "/v1/images/generations"
	imageModel = "z-image-turbo"
)

// imageConfig routes the chat model to Ollama and the image model to an
// sd-server at sdURL.
func imageConfig(sdURL string) harness.Config {
	return harness.Config{
		Backends: []harness.Backend{
			ollama.Backend("ollama", ""),
			{Name: "sdcpp", Kind: "sdcpp", URL: sdURL, Timeout: "8m"},
		},
		Models: map[string]string{ollama.Model(): "ollama", imageModel: "sdcpp"},
	}
}

func imageBody(model string) map[string]any {
	return map[string]any{"model": model, "prompt": "a red fox in snow", "size": "256x256"}
}

func postImage(model string) func() any {
	return func() any { return gateway.Client().Post(imagesPath, imageBody(model)) }
}

// These cases never reach an image model, so they run everywhere.
func TestImagesWithoutModel(t *testing.T) {
	down, err := harness.ClosedAddr()
	if err != nil {
		t.Fatal(err)
	}
	cfg := imageConfig("http://" + down)

	arena.Run(t, []arena.TestCase{
		{
			Name:   "a chat model on the images endpoint is rejected",
			Stubs:  []arena.Stub{gateway.Launch(cfg)},
			Action: postImage(ollama.Model()),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(400),
				arenahttp.AssertJSON("error.code", "unsupported_model"),
				rowWhere(`model = ? AND backend = 'ollama' AND status = 400`, ollama.Model()),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:   "an image model on the chat endpoint is rejected",
			Stubs:  []arena.Stub{gateway.Launch(cfg)},
			Action: post(chatBody(imageModel)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(400),
				arenahttp.AssertJSON("error.code", "unsupported_model"),
				rowWhere(`model = ? AND backend = 'sdcpp' AND status = 400`, imageModel),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:   "a down image backend is a 502 and is logged",
			Stubs:  []arena.Stub{gateway.Launch(cfg)},
			Action: postImage(imageModel),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(502),
				arenahttp.AssertJSON("error.code", "backend_unavailable"),
				rowWhere(`model = ? AND backend = 'sdcpp' AND status = 502 AND stream = 0 AND cancelled = 0`, imageModel),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
	})
}

// assertPNG checks that b64_json is a PNG of the requested size. The picture
// itself is not judged.
func assertPNG(v any) error {
	s, _ := v.(string)
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return fmt.Errorf("b64_json is not base64: %w", err)
	}
	img, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("b64_json is not a PNG: %w", err)
	}
	if img.Width != 256 || img.Height != 256 {
		return fmt.Errorf("image is %dx%d, want 256x256", img.Width, img.Height)
	}
	return nil
}

func TestImageGeneration(t *testing.T) {
	url := os.Getenv("SLT_SD_URL")
	if url == "" {
		t.Skip("SLT_SD_URL is not set: start an image model with `make sd` and set SLT_SD_URL=http://localhost:8082")
	}
	arena.Run(t, []arena.TestCase{{
		Name:   "a real sd-server returns an image and the request is logged",
		Stubs:  []arena.Stub{gateway.Launch(imageConfig(url))},
		Action: postImage(imageModel),
		Assertions: []arena.Assertion{
			arenahttp.AssertStatus(200),
			arenahttp.AssertJSONFunc("data.0.b64_json", assertPNG),
			rowWhere(`model = ? AND backend = 'sdcpp' AND status = 200 AND stream = 0 AND cancelled = 0
				AND prompt_tokens IS NULL AND total_ms > 0`, imageModel),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
