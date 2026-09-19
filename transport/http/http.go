// Package http is the HTTP transport (design §10): one request, one
// response, no semantics. Adapters build the request and interpret the
// body.
package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	stdhttp "net/http"
	"time"
)

// Client issues requests. The zero value uses a 60s timeout.
type Client struct {
	HTTP *stdhttp.Client
}

// Request is one HTTP call.
type Request struct {
	Method      string
	URL         string
	Header      stdhttp.Header
	ContentType string
	Body        []byte
}

// Response is the result of a call, body fully read.
type Response struct {
	Status   int
	Header   stdhttp.Header
	Body     []byte
	Duration time.Duration
}

// Do performs the request. Non-2xx statuses are returned as *StatusError
// with the body attached, so adapters can surface provider messages.
func (c *Client) Do(ctx context.Context, req Request) (Response, error) {
	hc := c.HTTP
	if hc == nil {
		hc = &stdhttp.Client{Timeout: 60 * time.Second}
	}
	r, err := stdhttp.NewRequestWithContext(ctx, req.Method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return Response{}, err
	}
	for k, v := range req.Header {
		r.Header[k] = v
	}
	if req.ContentType != "" {
		r.Header.Set("Content-Type", req.ContentType)
	}
	start := time.Now()
	resp, err := hc.Do(r)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	out := Response{Status: resp.StatusCode, Header: resp.Header, Body: body, Duration: time.Since(start)}
	if err != nil {
		return out, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return out, &StatusError{Status: resp.StatusCode, Body: body}
	}
	return out, nil
}

// StatusError is a non-2xx response.
type StatusError struct {
	Status int
	Body   []byte
}

func (e *StatusError) Error() string {
	b := e.Body
	if len(b) > 200 {
		b = append(b[:200:200], "..."...)
	}
	return fmt.Sprintf("http %d: %s", e.Status, bytes.TrimSpace(b))
}

// Multipart builds a multipart/form-data body with one file part and any
// number of text fields. It returns the body and its content type.
func Multipart(fileField, filename string, file []byte, fields map[string]string) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, "", err
		}
	}
	part, err := w.CreateFormFile(fileField, filename)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(file); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}
