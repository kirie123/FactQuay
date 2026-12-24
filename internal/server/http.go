package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kirie123/FactQuay/web"
)

func send(w http.ResponseWriter, status int, m M) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(m)
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/mcp" {
		s.mcpHTTP(w, r)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, web.ReviewPage)
		return
	}
	rid := uid()
	var q *request
	w.Header().Set("X-Request-ID", rid)
	defer func() {
		if p := recover(); p != nil {
			f, ok := p.(fault)
			if !ok {
				log.Printf("request %s failed %T", rid, p)
				f = fault{503, "UNAVAILABLE"}
			}
			if q != nil && q.actor != "" && q.tenant != "" && q.domain != "" {
				s.auditDenied(q, f.status)
			}
			if f.status == 429 || f.status == 503 {
				w.Header().Set("Retry-After", "1")
			}
			send(w, f.status, M{"code": f.code, "request_id": rid})
		}
	}()
	if !s.enter(r.Context()) {
		fail(503, "UNAVAILABLE")
	}
	defer func() { <-s.slots }()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		fail(401, "UNAUTHENTICATED")
	}
	require(len(r.URL.Path) < 512)
	q = &request{Context: ctx, rid: rid, status: 200, input: M{}, op: r.Method + " " + r.URL.Path, key: r.Header.Get("Idempotency-Key")}
	limit := int64(256 << 10)
	if r.URL.Path == "/v1/ingest-batches" {
		limit = 1 << 20
	}
	digest := hash(auth[7:])
	release := s.admit(q, r, digest)
	defer release()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		fail(413, "PAYLOAD_TOO_LARGE")
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		require(dec.Decode(&q.input) == nil && q.input != nil && dec.Decode(new(any)) == io.EOF)
	}
	out := s.execute(q, r, digest)
	send(w, q.status, out)
}
