// Package config loads and validates the gateway configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"time"

	"gopkg.in/yaml.v3"
)

// Backend kinds. Ollama and llama.cpp serve chat completions; sdcpp
// (stable-diffusion.cpp's sd-server) serves image generations.
const (
	KindOllama   = "ollama"
	KindLlamaCpp = "llamacpp"
	KindSDCpp    = "sdcpp"
)

const (
	defaultListen  = ":8080"
	defaultTimeout = 120 * time.Second
	defaultLogDB   = "infergate.db"
	defaultLogBuf  = 1024
)

// Config is the gateway configuration.
type Config struct {
	Listen    string             `yaml:"listen"`
	LogDB     string             `yaml:"log_db"`     // SQLite file for the request log
	LogBuffer int                `yaml:"log_buffer"` // records queued before new ones are dropped
	Backends  map[string]Backend `yaml:"backends"`
	Models    map[string]Model   `yaml:"models"`
}

// Backend is an upstream inference server.
type Backend struct {
	Kind    string        `yaml:"kind"`
	BaseURL string        `yaml:"base_url"`
	Timeout time.Duration `yaml:"timeout"`
}

// Model routes a public model name to a backend.
type Model struct {
	Backend string `yaml:"backend"`
}

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(data)
}

// Parse decodes and validates config YAML. Unknown fields are rejected so
// typos surface instead of being silently ignored.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) { // EOF: empty file
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Listen == "" {
		c.Listen = defaultListen
	}
	if c.LogDB == "" {
		c.LogDB = defaultLogDB
	}
	if c.LogBuffer == 0 {
		c.LogBuffer = defaultLogBuf
	}
	for name, b := range c.Backends {
		if b.Timeout == 0 {
			b.Timeout = defaultTimeout
			c.Backends[name] = b
		}
	}
}

// Validate reports every problem found, not just the first.
func (c *Config) Validate() error {
	var errs []error
	if c.LogBuffer < 0 {
		errs = append(errs, errors.New("log_buffer must not be negative"))
	}
	if len(c.Backends) == 0 {
		errs = append(errs, errors.New("no backends configured"))
	}
	if len(c.Models) == 0 {
		errs = append(errs, errors.New("no models configured"))
	}
	for _, name := range sortedKeys(c.Backends) {
		b := c.Backends[name]
		switch b.Kind {
		case KindOllama, KindLlamaCpp, KindSDCpp:
		default:
			errs = append(errs, fmt.Errorf("backend %q: unknown kind %q (want %q, %q or %q)", name, b.Kind, KindOllama, KindLlamaCpp, KindSDCpp))
		}
		if u, err := url.Parse(b.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("backend %q: base_url %q must be an http(s) URL", name, b.BaseURL))
		}
		if b.Timeout < 0 {
			errs = append(errs, fmt.Errorf("backend %q: timeout must not be negative", name))
		}
	}
	for _, name := range sortedKeys(c.Models) {
		if _, ok := c.Backends[c.Models[name].Backend]; !ok {
			errs = append(errs, fmt.Errorf("model %q: unknown backend %q", name, c.Models[name].Backend))
		}
	}
	return errors.Join(errs...)
}

// Route returns the backend name and settings for a model, or false if the
// model is not configured.
func (c *Config) Route(model string) (string, Backend, bool) {
	m, ok := c.Models[model]
	if !ok {
		return "", Backend{}, false
	}
	b, ok := c.Backends[m.Backend]
	return m.Backend, b, ok
}

// ModelNames returns the configured model names in sorted order.
func (c *Config) ModelNames() []string { return sortedKeys(c.Models) }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
