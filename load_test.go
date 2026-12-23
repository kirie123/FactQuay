package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Run separately on a disposable database. The fixture intentionally survives for inspection.
func TestTeamLoad(t *testing.T) {
	if os.Getenv("FQ_LOAD") != "1" {
		t.Skip("opt-in load test")
	}
	ctx := context.Background()
	url := os.Getenv("FQ_TEST_DATABASE")
	if url == "" {
		t.Fatal("test database required")
	}
	admin, e := pgxpool.New(ctx, url)
	check(e)
	defer admin.Close()
	cfg, e := pgxpool.ParseConfig(url)
	check(e)
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error { _, e := c.Exec(ctx, "set role fq_runtime"); return e }
	cfg.MaxConns = 16
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	check(e)
	defer pool.Close()
	srv := service{pool, make(chan struct{}, 32)}
	var tokens [60]string
	var tenants [3]string
	for i := range tenants {
		tenant := uid()
		tenants[i] = tenant
		_, e = admin.Exec(ctx, "insert into tenants(id) values($1)", tenant)
		check(e)
		_, e = admin.Exec(ctx, "insert into objects(tenant,domain,id,collection,data) select $1,'team',i::text,'candidates',jsonb_build_object('title','Sample '||i,'note',repeat('F',1950)) from generate_series(1,100000) i", tenant)
		check(e)
	}
	for i := range tokens {
		tokens[i] = uid()
		kind := "sales"
		if i >= 50 {
			kind = "analyst"
		}
		_, e = admin.Exec(ctx, "insert into identities values($1,$2,$3,'team',$4,now()+interval '1 hour',false)", hash(tokens[i]), tenants[i%3], uid(), kind)
		check(e)
	}
	var failures atomic.Int64
	var wg sync.WaitGroup
	var mu sync.Mutex
	samples := map[string][]time.Duration{}
	start := time.Now()

	for i := 0; i < 1200; i++ {
		time.Sleep(time.Until(start.Add(time.Duration(i) * 50 * time.Millisecond)))
		wg.Add(1)
		go func() {
			defer wg.Done()
			actor := i % 60
			path, method, body, kind := "/v1/records/search", http.MethodPost, `{"collection":"candidates"}`, "list"
			switch i % 10 {
			case 6, 7:
				path, method, body, kind = fmt.Sprintf("/v1/records/%d", 1+(i*997)%100000), "GET", "", "read"
			case 8, 9:
				if actor < 50 {
					path, body, kind = fmt.Sprintf("/v1/records/%d/activities", 1+(i*37)%100000), `{"note":"load"}`, "append"
				}
			}
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+tokens[actor])
			r.Header.Set("Idempotency-Key", uid())
			w := httptest.NewRecorder()
			at := time.Now()
			srv.ServeHTTP(w, r)
			elapsed := time.Since(at)
			if w.Code != 200 {
				failures.Add(1)
			}
			mu.Lock()
			defer mu.Unlock()
			samples[kind] = append(samples[kind], elapsed)
		}()
	}
	wg.Wait()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("duration=%v failures=%d heap_alloc=%d system=%d", time.Since(start), failures.Load(), mem.HeapAlloc, mem.Sys)
	for kind, v := range samples {
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		t.Logf("%s n=%d p50=%v p95=%v p99=%v", kind, len(v), v[len(v)/2], v[len(v)*95/100], v[len(v)*99/100])
	}
	if failures.Load() > 0 {
		t.Fail()
	}
}
