package proxy

import (
	"encoding/json"
	"net/http"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
)

const modelsPath = "/v1/models"

type modelList struct {
	Object string        `json:"object"`
	Data   []modelObject `json:"data"`
}

type modelObject struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
	// Type is "chat" or "image". It is not part of the OpenAI format; clients
	// use it to pick the endpoint.
	Type string `json:"type"`
}

// models lists the configured models in the OpenAI list format. It is answered
// from the config, not by asking the backends, so it works while one is down.
func (p *Proxy) models(w http.ResponseWriter, _ *http.Request) {
	list := modelList{Object: "list", Data: []modelObject{}}
	for _, name := range p.cfg.ModelNames() {
		typ := "chat"
		if _, b, ok := p.cfg.Route(name); ok && b.Kind == config.KindSDCpp {
			typ = "image"
		}
		list.Data = append(list.Data, modelObject{
			ID:      name,
			Object:  "model",
			Created: p.started,
			OwnedBy: p.cfg.Models[name].Backend,
			Type:    typ,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}
