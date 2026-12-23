package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// Run against a fresh database and the full integration suite only.
func verifyAuditRoutes(t *testing.T, ops []string) {
	t.Helper()
	patterns := map[string]bool{"POST /v1/proposals/{id}/confirmations": true, "POST /v1/proposals/{id}/decisions": true}
	for _, e := range endpoints {
		path := "/v1/" + e.path
		if strings.HasPrefix(e.path, "admin/") {
			path = "/" + e.path
		}
		patterns[e.method+" "+path] = true
	}
	t.Logf("checking %d distinct API routes against committed requests", len(patterns))
	for pattern := range patterns {
		match := regexp.MustCompile("^" + strings.ReplaceAll(pattern, "{id}", "[^/]+") + "$")
		found := false
		for _, op := range ops {
			if match.MatchString(op) {
				found = true
				break
			}
		}
		if !found {
			t.Error("no successful audited request for", pattern)
		}
	}
}

func TestInputBoundaries(t *testing.T) {
	for _, raw := range []string{"null", "{}{}", "[]", "{", "{} ", ""} {
		var body M
		if readBody(strings.NewReader(raw), &body, 2) {
			t.Errorf("accepted %q", raw)
		}
	}
	var body M
	if !readBody(strings.NewReader("{}"), &body, 2) {
		t.Fatal("rejected exact limit")
	}
	var help strings.Builder
	usage(&help)
	for _, e := range endpoints {
		if !strings.Contains(help.String(), e.cli) {
			t.Fatal("missing help for", e.cli)
		}
	}
	t.Setenv("FQ_TOKEN", "test")
	for _, s := range []string{"records find x --limit bad", "whoami x", "records find x --limit 0", "jobs advance ../foo"} {
		if cli(strings.Fields(s)) != 2 {
			t.Fatal("invalid argument accepted", s)
		}
	}
}

// Check request construction separately from database-backed business cases.
func TestEndpointTransport(t *testing.T) {
	for _, e := range endpoints {
		t.Run(e.cli, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := "/v1/" + strings.ReplaceAll(e.path, "{id}", "R1")
				if strings.HasPrefix(e.path, "admin/") {
					path = "/" + e.path
				}
				if r.Method != e.method || r.URL.Path != path || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("unexpected request", r.Method, r.URL.Path)
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if r.Method == "GET" {
					if len(raw) != 0 || r.URL.Query().Get("cursor") != "c+" {
						t.Error("bad query")
					}
				} else if string(raw) != "{\"cursor\":\"c+\"}" {
					t.Error("bad payload")
				}
				if e.writes() && r.Header.Get("Idempotency-Key") != "key" {
					t.Error("lost key")
				}
				fmt.Fprint(w, "{\"ok\":true}")
			}))
			defer srv.Close()
			c := client{base: srv.URL, token: "test"}
			if e.writes() {
				if _, code := c.invoke(context.Background(), e, "R1", "", nil); code != 422 {
					t.Fatal("missing key accepted")
				}
			}
			out, code := c.invoke(context.Background(), e, "R1", "key", M{"cursor": "c+"})
			if code != 200 || out["ok"] != true {
				t.Fatal(code, out)
			}
		})
	}
}
