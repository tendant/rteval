package http

import (
	"context"
	"errors"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"testing"
)

func TestDoAndMultipart(t *testing.T) {
	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if r.URL.Path == "/fail" {
			stdhttp.Error(w, `{"error":"nope"}`, 400)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			stdhttp.Error(w, err.Error(), 400)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			stdhttp.Error(w, err.Error(), 400)
			return
		}
		b, _ := io.ReadAll(f)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"`+hdr.Filename+`","len":`+itoa(len(b))+`,"model":"`+r.FormValue("model")+`","auth":"`+r.Header.Get("Authorization")+`"}`)
	}))
	defer srv.Close()

	body, ct, err := Multipart("file", "a.wav", []byte{1, 2, 3}, map[string]string{"model": "m"})
	if err != nil {
		t.Fatal(err)
	}
	var c Client
	resp, err := c.Do(context.Background(), Request{Method: "POST", URL: srv.URL, ContentType: ct, Body: body,
		Header: stdhttp.Header{"Authorization": {"Bearer x"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"name":"a.wav","len":3,"model":"m","auth":"Bearer x"}`
	if resp.Status != 200 || string(resp.Body) != want {
		t.Errorf("%d %s", resp.Status, resp.Body)
	}

	_, err = c.Do(context.Background(), Request{Method: "GET", URL: srv.URL + "/fail"})
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 400 {
		t.Errorf("expected StatusError, got %v", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestExtractString(t *testing.T) {
	body := []byte(`{"text":"a","choices":[{"message":{"content":"b"}}],"n":1}`)
	for path, want := range map[string]string{"text": "a", "choices.0.message.content": "b"} {
		if got, err := ExtractString(body, path); err != nil || got != want {
			t.Errorf("%s: %q %v", path, got, err)
		}
	}
	for _, path := range []string{"missing", "choices.1.message", "n", "text.x"} {
		if _, err := ExtractString(body, path); err == nil {
			t.Errorf("%s should fail", path)
		}
	}
}
