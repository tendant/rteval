// Package http is the HTTP transport (design §10): one request, one
// response, no semantics. Adapters build the request and interpret the
// body.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	stdhttp "net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tendant/rteval/fault"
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
// with the body attached, so adapters can surface the target's messages.
// A fault.Spec on ctx with network latency delays the request and the
// response by that latency (plus jitter) each.
func (c *Client) Do(ctx context.Context, req Request) (Response, error) {
	hc := c.HTTP
	if hc == nil {
		hc = &stdhttp.Client{Timeout: 60 * time.Second}
	}
	var delay *fault.Delayer
	if spec := fault.FromContext(ctx); spec != nil && spec.Network != nil {
		delay = fault.NewDelayer(*spec.Network)
		if err := fault.Wait(ctx, delay.Next()); err != nil {
			return Response{}, err
		}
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
	if delay != nil {
		if werr := fault.Wait(ctx, delay.Next()); werr != nil {
			return Response{}, werr
		}
	}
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

// ExtractString reads a string at a dotted path in a JSON document, e.g.
// "text" or "choices.0.message.content". Numeric segments index arrays.
func ExtractString(body []byte, path string) (string, error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "", fmt.Errorf("response is not JSON: %w", err)
	}
	cur := v
	for _, key := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[key]
			if !ok {
				return "", fmt.Errorf("response has no %q field", path)
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) {
				return "", fmt.Errorf("response has no %q field", path)
			}
			cur = node[i]
		default:
			return "", fmt.Errorf("response has no %q field", path)
		}
	}
	s, ok := cur.(string)
	if !ok {
		return "", fmt.Errorf("response field %q is not a string", path)
	}
	return s, nil
}
