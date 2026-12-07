package testtarget

import (
	"encoding/json"
	"net/http"
	"time"
)

// BackendServer imitates a chat completions endpoint with tool calling,
// for the runner's delegation backend: asked with tools, it calls the
// first one with each argument's example; once the tool answered, it
// says "Done." Deterministic, so goldens can run delegation offline.
// ?delay=2s delays every answer, as a slow backend model would.
type BackendServer struct{}

func (BackendServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d, err := time.ParseDuration(r.URL.Query().Get("delay")); err == nil {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return
		}
	}
	var req struct {
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name       string `json:"name"`
				Parameters struct {
					Properties map[string]struct {
						Examples []any `json:"examples"`
					} `json:"properties"`
				} `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	msg := map[string]any{"role": "assistant", "content": "Done."}
	answered := len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "tool"
	if !answered && len(req.Tools) > 0 {
		fn := req.Tools[0].Function
		args := map[string]any{}
		for k, p := range fn.Parameters.Properties {
			if len(p.Examples) > 0 {
				args[k] = p.Examples[0]
			}
		}
		b, _ := json.Marshal(args)
		msg = map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
			"id": "bk_1", "type": "function", "function": map[string]any{"name": fn.Name, "arguments": string(b)}}}}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
}
