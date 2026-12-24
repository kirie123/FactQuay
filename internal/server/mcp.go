package server

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kirie123/FactQuay/internal/client"
)

// Internal calls use the exact HTTP middleware, without forwarding credentials over the network.
type localTransport struct{ handler http.Handler }
type localResponse struct {
	header http.Header
	status int
	bytes.Buffer
}

func (w *localResponse) Header() http.Header { return w.header }

func (w *localResponse) WriteHeader(status int) { w.status = status }

func (t localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	w := localResponse{header: make(http.Header), status: 200}
	t.handler.ServeHTTP(&w, r)
	return &http.Response{StatusCode: w.status, Header: w.header, Body: io.NopCloser(&w.Buffer), Request: r}, nil
}

func (s *service) mcpHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	if r.Header.Get("Origin") != "" {
		w.WriteHeader(403)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		w.WriteHeader(401)
		return
	}
	c := client.New("http://localhost", token, localTransport{s})
	who, status := c.Invoke(r.Context(), client.ByTool("fq_context"), "", "", nil)
	if status != 200 {
		send(w, status, who)
		return
	}
	if who.Str("role") != "analyst" {
		w.WriteHeader(403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server { return c.Tools(who) }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}).ServeHTTP(w, r)
}
