package proxy

import (
	"encoding/json"
	"net/http"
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
}

// models lists the configured models in the OpenAI list format. It is answered
// from the config, not by asking the backends, so it works while one is down.
func (p *Proxy) models(w http.ResponseWriter, _ *http.Request) {
	list := modelList{Object: "list", Data: []modelObject{}}
	for _, name := range p.cfg.ModelNames() {
		list.Data = append(list.Data, modelObject{
			ID:      name,
			Object:  "model",
			Created: p.started,
			OwnedBy: p.cfg.Models[name].Backend,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}
