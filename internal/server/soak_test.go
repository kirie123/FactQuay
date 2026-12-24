package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type sample struct {
	mu        sync.Mutex
	durations map[string][]time.Duration
	failures  atomic.Int64
}

func (st *sample) report(t *testing.T, elapsed time.Duration) {
	st.mu.Lock()
	buckets := st.durations
	st.durations = map[string][]time.Duration{}
	st.mu.Unlock()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("elapsed=%s heap=%d sys=%d routines=%d failures=%d", elapsed.Round(time.Second), mem.HeapAlloc, mem.Sys, runtime.NumGoroutine(), st.failures.Load())
	for k, d := range buckets {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		t.Logf("%s n=%d p95=%s p99=%s", k, len(d), d[len(d)*95/100].Round(time.Microsecond), d[len(d)*99/100].Round(time.Microsecond))
	}
}

func TestSoak(t *testing.T) {
	run := os.Getenv("FQ_SOAK")
	if run == "" {
		t.Skip("set FQ_SOAK to a duration on a disposable database")
	}
	duration, e := time.ParseDuration(run)
	check(e)
	if duration < time.Second || duration > 8*time.Hour || os.Getenv("FQ_TEST_DATABASE") == "" {
		t.Fatal("invalid load environment")
	}
	ctx := context.Background()
	url := os.Getenv("FQ_TEST_DATABASE")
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
	srv := newService(pool)
	stats := sample{durations: map[string][]time.Duration{}}
	var groups [3]string
	var people [60]string
	var collectors, extractors [3]string
	sql := func(query string, params ...any) { _, e := admin.Exec(ctx, query, params...); check(e) }
	makeUser := func(tenant, actor, role string) string {
		token := uid()
		sql("insert into identities values($1,$2,$3,'team',$4,now()+interval '10 hours',false)", hash(token), tenant, actor, role)
		return token
	}
	for i := range groups {
		tenant := uid()
		groups[i] = tenant
		sql("insert into tenants(id) values($1)", tenant)
		sql("insert into objects(tenant,domain,id,collection,data) select $1,'team',i::text,'candidates',jsonb_build_object('title','Sample '||i,'note',repeat('F',1950)) from generate_series(1,100000) i", tenant)
		collectors[i] = makeUser(tenant, "collector", "collector")
		extractors[i] = makeUser(tenant, "processor", "extractor")
		sql("insert into watches(tenant,domain,id,collector,remaining) values($1,'team','W','collector',2000000)", tenant)
	}
	for i := range people {
		kind := "sales"
		if i >= 50 {
			kind = "analyst"
		}
		people[i] = makeUser(groups[i%3], fmt.Sprint(i), kind)
	}
	call := func(token, path string, in M, label string) M {
		raw, e := json.Marshal(in)
		check(e)
		method := "POST"
		if in == nil {
			raw = nil
			method = "GET"
		}
		req := httptest.NewRequest(method, "/v1/"+path, bytes.NewReader(raw))
		req.Header.Set("Idempotency-Key", uid())
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		start := time.Now()
		srv.ServeHTTP(w, req)
		d := time.Since(start)
		stats.mu.Lock()
		stats.durations[label] = append(stats.durations[label], d)
		stats.mu.Unlock()
		if w.Code != 200 {
			if stats.failures.Add(1) <= 5 {
				t.Logf("request failed %s %d %s", label, w.Code, w.Body.String())
			}
			return nil
		}
		var result M
		check(json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	var wg sync.WaitGroup
	var generated, finished atomic.Int64
	start := time.Now()
	for i := range groups {
		wg.Add(2)
		go func() {
			defer wg.Done()
			var lease M
			var last time.Time
			for round := 0; time.Since(start) < duration; round++ {
				if time.Since(last) > 40*time.Second {
					op := "leases"
					if lease != nil {
						op += "/" + lease.Str("lease_id") + "/renew"
					} else {
						lease = M{"watch_id": "W"}
					}
					lease = call(collectors[i], op, lease, "lease")
					if lease == nil {
						return
					}
					lease["watch_id"] = "W"
					last = time.Now()
				}
				items := []M{}
				for j := range 50 {
					key := j % 10
					items = append(items, M{"external_id": fmt.Sprintf("item-%d-%d", round, key), "version": 1, "excerpt": "Synthetic source"})
				}
				page := M{"watch_id": "W", "generation": lease["generation"], "lease_id": lease["lease_id"], "checkpoint_version": round, "from": lease.Str("resume_from"), "next": fmt.Sprint(round + 1), "parsed": true, "items": items}
				res := call(collectors[i], "ingest-batches", page, fmt.Sprintf("batch%d", i))
				if res == nil || integer(res["added"]) != 10 {
					t.Errorf("page failure at %d", round)
					return
				}
				generated.Add(10)
				lease["resume_from"] = page["next"]
				lease["checkpoint_version"] = round + 1
				time.Sleep(time.Until(start.Add(time.Duration(round+1) * 1500 * time.Millisecond)))
			}
		}()
		go func() {
			defer wg.Done()
			for round := 0; time.Since(start) < duration; round++ {
				v := call(extractors[i], "extractions/claim", M{"watch_id": "W"}, "claim")
				if v != nil && v.Str("status") != "empty" {
					result := call(extractors[i], "extractions/"+v.Str("extraction_id")+"/results", M{"generation": v["generation"], "status": "done"}, "finish")
					if result != nil && result.Str("status") == "done" {
						finished.Add(1)
					}
				}
				time.Sleep(time.Until(start.Add(time.Duration(round+1) * 120 * time.Millisecond)))
			}
		}()
	}
	for i := 0; time.Since(start) < duration; i++ {
		if i > 0 && i%5400 == 0 {
			stats.report(t, time.Since(start))
			t.Logf("generated=%d finished=%d", generated.Load(), finished.Load())
		}
		if stats.failures.Load() > 50 {
			t.Error("too many errors")
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			actor := i % 60
			switch i % 9 {
			case 6, 7:
				call(people[actor], fmt.Sprintf("records/%d", i%100000+1), nil, "read")
			case 8:
				call(people[i%50], fmt.Sprintf("records/%d/activities", i%100000+1), M{"note": "follow up"}, "write")
			default:
				call(people[actor], "records/search", M{"collection": "candidates"}, fmt.Sprintf("list%d", actor%3))
			}
		}()
		time.Sleep(time.Until(start.Add(time.Duration(i+1) * time.Second / 18)))
	}
	wg.Wait()
	stats.report(t, time.Since(start))
	t.Logf("generated=%d finished=%d", generated.Load(), finished.Load())
	if generated.Load() == 0 || stats.failures.Load() > 0 || generated.Load()-finished.Load() > 90 {
		t.Fail()
	}
}
