package testtarget

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Translations is the mock translator's dictionary (English → German),
// covering the golden scenarios. Unknown inputs are echoed with a marker.
var Translations = map[string]string{
	"Transfer $1,520.35 to account 493817 by Friday.": "Überweisen Sie $1.520,35 bis Freitag auf das Konto 493817.",
	"Where is the train station?":                     "Wo ist der Bahnhof?",
}

// TranslateServer imitates a JSON translation endpoint:
// {"text": ...} in, {"translation": ...} out. Query knobs:
//
//	delay=<duration>    respond after this delay
//	status=<code>       respond with this HTTP status and an error body
//	mutate=<from>:<to>  replace from with to in the output (entity corruption)
//	shape=chat          respond in chat-completions shape (choices.0.message.content)
//	                    and read the input from messages[-1].content
type TranslateServer struct{}

// ServeHTTP implements http.Handler.
func (TranslateServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
		code, _ := strconv.Atoi(v)
		http.Error(w, fmt.Sprintf(`{"error":{"message":"injected status %d"}}`, code), code)
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":{"message":"JSON body required"}}`, http.StatusBadRequest)
		return
	}
	var text string
	chat := q.Get("shape") == "chat"
	if chat {
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			if last, ok := msgs[len(msgs)-1].(map[string]any); ok {
				text, _ = last["content"].(string)
			}
		}
	} else {
		text, _ = body["text"].(string)
	}
	if text == "" {
		http.Error(w, `{"error":{"message":"text is required"}}`, http.StatusBadRequest)
		return
	}
	out, ok := Translations[strings.TrimSpace(text)]
	if !ok {
		out = "[de] " + text
	}
	if v := q.Get("mutate"); v != "" {
		if from, to, ok := strings.Cut(v, ":"); ok {
			out = strings.ReplaceAll(out, from, to)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if chat {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": out}}}})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"translation": out, "detected_source_language": "en"})
}
