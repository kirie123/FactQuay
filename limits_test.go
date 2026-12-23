package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsolationBudgets(t *testing.T) {
	l := limits{active: map[string]int{}}
	ctx := context.Background()
	release := l.acquire(ctx, map[string]int{"collection": 4, "tenant a": 1})
	func() {
		defer func() {
			if recover() != (fault{429, "RATE_LIMITED"}) {
				t.Error("expected 429")
			}
		}()
		_ = l.acquire(ctx, map[string]int{"tenant a": 1})
	}()
	other := l.acquire(ctx, map[string]int{"collection": 4, "tenant b": 1})
	human := l.acquire(ctx, map[string]int{"interactive": 10})
	other()
	human()
	release()
	if len(l.active) != 0 {
		t.Fatal("counter leak")
	}
}
func TestPublicSurface(t *testing.T) {
	s := newService(nil)
	for _, test := range []struct {
		path string
		code int
	}{{"/", 200}, {"/v1/context", 401}, {"/admin/v1/audit", 401}} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", test.path, nil))
		if w.Code != test.code {
			t.Error(test.path, w.Code)
		}
	}
}
func TestClientContracts(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range endpoints {
		if seen[e.cli] {
			t.Fatal("duplicate command", e.cli)
		}
		seen[e.cli] = true
		if e.tool != "" {
			if seen[e.tool] {
				t.Fatal("duplicate tool", e.tool)
			}
			seen[e.tool] = true
			if e.writes() && e.tool != "fq_observe" && e.tool != "fq_propose" {
				t.Fatal("unexpected machine write", e)
			}
		}
		if strings.Contains(e.path, "{id}") {
			_, status := (client{}).invoke(context.Background(), e, "../admin", "test", M{})
			if status != 422 {
				t.Fatalf("bad identifier allowed: %s", e.cli)
			}
		}
	}
}
