package main

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type limits struct {
	mu     sync.Mutex
	active map[string]int
}

func (l *limits) acquire(ctx context.Context, caps map[string]int) func() {
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	retry := time.NewTicker(5 * time.Millisecond)
	defer retry.Stop()
	for {
		l.mu.Lock()
		ok := true
		for key, limit := range caps {
			if l.active[key] >= limit {
				ok = false
				break
			}
		}
		if ok {
			for key := range caps {
				l.active[key]++
			}
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				for key := range caps {
					l.active[key]--
					if l.active[key] == 0 {
						delete(l.active, key)
					}
				}
			}
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			fail(503, "UNAVAILABLE")
		case <-timer.C:
			fail(429, "RATE_LIMITED")
		case <-retry.C:
		}
	}
}

type service struct {
	db      *pgxpool.Pool
	slots   chan struct{}
	waiting chan struct{}
	limits  limits
}

func newService(pool *pgxpool.Pool) *service {
	return &service{db: pool, slots: make(chan struct{}, 38), waiting: make(chan struct{}, 64), limits: limits{active: map[string]int{}}}
}
func (s *service) enter(ctx context.Context) bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
	}
	select {
	case s.waiting <- struct{}{}:
		defer func() { <-s.waiting }()
	default:
		return false
	}
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}
func workClass(path string) (string, int, int) {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) > 1 {
		switch parts[1] {
		case "leases", "ingest-batches", "extractions":
			return "collect", 4, 2
		case "jobs", "snapshots", "subscriptions", "changes", "actions":
			return "background", 2, 1
		}
	}
	return "interactive", 10, 6
}
func (s *service) admit(q *request, r *http.Request, digest []byte) func() {
	var actor, role string
	e := s.db.QueryRow(q, "select tenant,actor,kind from identities where digest=$1 and not revoked and expires>clock_timestamp()", digest).Scan(&q.tenant, &actor, &role)
	if e != nil {
		if !errors.Is(e, pgx.ErrNoRows) {
			fail(503, "UNAVAILABLE")
		}
		fail(401, "UNAUTHENTICATED")
	}
	class, total, perTenant := workClass(r.URL.Path)
	caps := map[string]int{class: total, class + " tenant " + q.tenant: perTenant, class + " actor " + q.tenant + " " + actor: 2}
	if class == "interactive" && (role == "analyst" || role == "collector" || role == "extractor" || role == "consumer") {
		caps["automated"] = 6
	}
	return s.limits.acquire(q, caps)
}
