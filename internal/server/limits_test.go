package server

import (
	"context"
	"net/http/httptest"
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
