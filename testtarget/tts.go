package testtarget

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/tendant/rteval/media"
)

// TTSServer imitates a batch text-to-speech HTTP endpoint of the common
// shape (JSON {"input": text, ...} in, audio bytes out). Speech is a tone
// whose length is proportional to the text (70 ms per character, at
// least 300 ms). Query knobs:
//
//	delay=<duration>   respond after this delay (time to first audio)
//	status=<code>      respond with this HTTP status and an error body
//	rate=<hz>          sample rate of the returned audio (default 16000)
//	silent=true        return digital silence
//	clip=true          return a full-scale square wave (clipping)
//	format=pcm         return raw PCM16 instead of WAV
type TTSServer struct{}

// ServeHTTP implements http.Handler.
func (TTSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	text, _ := body["input"].(string)
	if text == "" {
		http.Error(w, `{"error":{"message":"input is required"}}`, http.StatusBadRequest)
		return
	}
	format := media.Format{SampleRate: 16000, Channels: 1}
	if v := q.Get("rate"); v != "" {
		format.SampleRate, _ = strconv.Atoi(v)
	}
	dur := time.Duration(len(text)) * 70 * time.Millisecond
	if dur < 300*time.Millisecond {
		dur = 300 * time.Millisecond
	}
	var pcm []byte
	switch {
	case q.Get("silent") == "true":
		pcm = media.Silence(format, dur)
	case q.Get("clip") == "true":
		pcm = make([]byte, format.FrameBytes(dur))
		for i := 0; i+1 < len(pcm); i += 2 {
			v := int16(math.MaxInt16)
			if (i/2/40)%2 == 1 {
				v = math.MinInt16
			}
			binary.LittleEndian.PutUint16(pcm[i:], uint16(v))
		}
	default:
		pcm = media.Tone(format, 220, 0.4, dur)
	}
	if q.Get("format") == "pcm" {
		w.Header().Set("Content-Type", "audio/pcm")
		w.Write(pcm)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	media.WriteWAV(w, format, pcm)
}
