package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
)

// errorBody is the OpenAI error envelope.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

func writeError(w http.ResponseWriter, status int, typ, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: errorDetail{Message: msg, Type: typ, Code: code}})
}

// backendFailure maps an error from calling the backend to an HTTP status.
// The second result is false when the client went away, in which case there
// is nobody to answer.
func backendFailure(err error) (status int, code string, respond bool) {
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return 0, "", false
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return http.StatusGatewayTimeout, "backend_timeout", true
	default:
		return http.StatusBadGateway, "backend_unavailable", true
	}
}
