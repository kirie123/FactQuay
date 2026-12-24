package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kirie123/FactQuay/internal/api"
)

type M = api.M

type Client struct {
	base, token string
	transport   http.RoundTripper
}

func (c Client) Invoke(ctx context.Context, e Endpoint, id, key string, in M) (M, int) {
	invalid := M{"code": "INVALID_INPUT"}
	if strings.Contains(e.path, "{id}") && !api.ValidID(id) || e.writes() && key == "" {
		return invalid, 422
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return invalid, 400
	}
	if e.method == "GET" {
		raw = nil
	}
	addr := strings.TrimRight(c.base, "/") + strings.ReplaceAll(e.route(), "{id}", id)
	req, err := http.NewRequestWithContext(ctx, e.method, addr, bytes.NewReader(raw))
	if err != nil {
		return invalid, 400
	}
	if e.method == "GET" {
		params := req.URL.Query()
		for _, key := range []string{"cursor", "subscription", "part"} {
			if in.Str(key) != "" {
				params.Set(key, in.Str(key))
			}
		}
		req.URL.RawQuery = params.Encode()
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	h := http.Client{Transport: c.transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := h.Do(req)
	if err != nil {
		return M{"code": "UNKNOWN_OUTCOME"}, 503
	}
	defer resp.Body.Close()
	var out M
	if json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&out) != nil {
		return M{"code": "INVALID_RESPONSE"}, 503
	}
	return out, resp.StatusCode
}

func New(base, token string, transport http.RoundTripper) Client {
	return Client{base: base, token: token, transport: transport}
}
