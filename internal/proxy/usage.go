package proxy

import "encoding/json"

// usage is the OpenAI token usage block. Fields are pointers so a backend
// that omits them leaves them unknown instead of zero.
type usage struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
}

// parseUsage reads the "usage" object of a non-streaming response.
func parseUsage(body []byte) *usage {
	var resp struct {
		Usage *usage `json:"usage"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return nil
	}
	return resp.Usage
}

// injectIncludeUsage sets stream_options.include_usage=true so the backend
// reports token counts in the final chunk, keeping any other stream_options
// the client sent. If the body is not a JSON object it is returned unchanged.
func injectIncludeUsage(body []byte) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return body
	}
	opts := map[string]json.RawMessage{}
	if raw, ok := obj["stream_options"]; ok {
		if json.Unmarshal(raw, &opts) != nil || opts == nil {
			opts = map[string]json.RawMessage{}
		}
	}
	opts["include_usage"] = json.RawMessage("true")
	optsJSON, err := json.Marshal(opts)
	if err != nil {
		return body
	}
	obj["stream_options"] = optsJSON
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// chunk is the part of a streaming chunk that logging needs.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string          `json:"content"`
			Reasoning        string          `json:"reasoning"`
			ReasoningContent string          `json:"reasoning_content"`
			ToolCalls        json.RawMessage `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *usage `json:"usage"`
}

// hasToken reports whether the chunk carries generated output, which is what
// time-to-first-token waits for (the opening role-only chunk does not count).
func (c *chunk) hasToken() bool {
	for _, ch := range c.Choices {
		d := ch.Delta
		if d.Content != "" || d.Reasoning != "" || d.ReasoningContent != "" ||
			(len(d.ToolCalls) > 0 && string(d.ToolCalls) != "null" && string(d.ToolCalls) != "[]") {
			return true
		}
	}
	return false
}
