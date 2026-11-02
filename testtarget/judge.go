package testtarget

import (
	"encoding/json"
	"net/http"
	"sync"
)

// JudgeServer imitates a model judge over the generic text HTTP shape:
// {"text": prompt} in, {"text": answer} out, where the answer is the
// verdict JSON the judge oracle expects. Query knobs:
//
//	verdict=pass|fail   the verdict to return (default pass)
//	garbage=true        answer with prose instead of JSON
//
// GET returns the last prompt received, for inspecting what a judge saw.
type JudgeServer struct {
	mu   sync.Mutex
	last string
}

// ServeHTTP implements http.Handler.
func (j *JudgeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		j.mu.Lock()
		defer j.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"last_prompt": j.last})
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Text == "" {
		http.Error(w, `{"error":{"message":"{\"text\": prompt} required"}}`, http.StatusBadRequest)
		return
	}
	j.mu.Lock()
	j.last = body.Text
	j.mu.Unlock()
	q := r.URL.Query()
	answer := `{"verdict": "pass", "score": 0.9, "reason": "mock judge: pass"}`
	switch {
	case q.Get("garbage") == "true":
		answer = "I think the agent did fine overall."
	case q.Get("verdict") == "fail":
		answer = `{"verdict": "fail", "score": 0.1, "reason": "mock judge: fail"}`
	}
	json.NewEncoder(w).Encode(map[string]string{"text": answer})
}
