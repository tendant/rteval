package testtarget

import (
	"net/url"
	"testing"
	"time"
)

func TestFromQuery(t *testing.T) {
	q, _ := url.ParseQuery("stop_latency=500ms&vad_threshold=0.1&error_after=2s&tone_hz=440")
	c, err := DefaultConfig().FromQuery(q)
	if err != nil {
		t.Fatal(err)
	}
	if c.StopLatency != 500*time.Millisecond || c.VADThreshold != 0.1 || c.ErrorAfter != 2*time.Second || c.ToneHz != 440 {
		t.Errorf("%+v", c)
	}
	if c.ResponseDelay != DefaultConfig().ResponseDelay {
		t.Error("untouched field changed")
	}
	if _, err := DefaultConfig().FromQuery(url.Values{"response_delay": {"soon"}}); err == nil {
		t.Error("bad duration should fail")
	}
}
