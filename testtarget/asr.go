package testtarget

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tendant/rteval/media"
)

// DefaultTranscript is what ASRServer returns unless overridden. It is the
// reference transcript of fixtures/transfer-request.wav, so the golden ASR
// scenario passes against the mock and against a real recogniser.
const DefaultTranscript = "Transfer $1,520.35 to account 493817."

// ASRServer imitates a batch speech-to-text HTTP endpoint of the common
// shape (multipart `file` + `model`, JSON {"text": ...}). Query knobs:
//
//	transcript=<text>   return this text instead of DefaultTranscript
//	mutate=<from>:<to>  replace from with to in the returned text (entity
//	                    corruption for the entities oracle)
//	delay=<duration>    respond after this delay
//	status=<code>       respond with this HTTP status and an error body
type ASRServer struct{}

// ServeHTTP implements http.Handler.
func (ASRServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":{"message":"POST required"}}`, http.StatusMethodNotAllowed)
		return
	}
	if v := q.Get("delay"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		time.Sleep(d)
	}
	if v := q.Get("status"); v != "" {
		var code int
		fmt.Sscanf(v, "%d", &code)
		http.Error(w, fmt.Sprintf(`{"error":{"message":"injected status %d"}}`, code), code)
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, `{"error":{"message":"multipart/form-data required"}}`, http.StatusBadRequest)
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, `{"error":{"message":"missing file field"}}`, http.StatusBadRequest)
		return
	}
	defer f.Close()
	format, pcm, err := media.ReadWAV(f)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":{"message":"bad wav: %s"}}`, err), http.StatusBadRequest)
		return
	}
	text := DefaultTranscript
	if v := q.Get("transcript"); v != "" {
		text = v
	}
	if v := q.Get("mutate"); v != "" {
		if from, to, ok := strings.Cut(v, ":"); ok {
			text = strings.ReplaceAll(text, from, to)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"text":        text,
		"duration_ms": format.Duration(len(pcm)).Milliseconds(),
		"model":       r.FormValue("model"),
	})
}
