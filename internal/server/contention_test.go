package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestContention(t *testing.T) {
	url := os.Getenv("FQ_TEST_DATABASE")
	if url == "" || os.Getenv("FQ_STRESS") != "1" {
		t.Skip("opt-in stress test")
	}
	ctx := context.Background()
	admin, e := pgxpool.New(ctx, url)
	check(e)
	defer admin.Close()
	cfg, e := pgxpool.ParseConfig(url)
	check(e)
	cfg.MaxConns = 16
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error { _, e := c.Exec(ctx, "set role fq_runtime"); return e }
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	check(e)
	defer pool.Close()
	s := newService(pool)
	tenant := uid()
	_, e = admin.Exec(ctx, "insert into tenants(id) values($1)", tenant)
	check(e)
	var users [50]string
	for i := range users {
		users[i] = uid()
		_, e = admin.Exec(ctx, "insert into identities values($1,$2,$3,'a','sales',now()+interval '1 hour',false)", hash(users[i]), tenant, uid())
		check(e)
	}
	var retries, conflicts atomic.Int64
	for i := range 100 {
		id := fmt.Sprint(i)
		_, e = admin.Exec(ctx, "insert into objects(tenant,domain,id,collection,data) values($1,'a',$2,'candidates','{}')", tenant, id)
		check(e)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var wins atomic.Int64
		for _, token := range users {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				key := uid()
				for attempt := 0; attempt < 5; attempt++ {
					r := httptest.NewRequest("POST", "/v1/records/"+id+"/assignments", strings.NewReader(`{"revision":1}`))
					r.Header.Set("Idempotency-Key", key)
					r.Header.Set("Authorization", "Bearer "+token)
					w := httptest.NewRecorder()
					s.ServeHTTP(w, r)
					switch w.Code {
					case 200:
						wins.Add(1)
						return
					case 409:
						conflicts.Add(1)
						return
					case 429, 503:
						retries.Add(1)
					default:
						t.Errorf("response %d", w.Code)
						return
					}
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("round %d wins %d", i, wins.Load())
		}
	}
	var n int
	check(admin.QueryRow(ctx, "select count(*) from events where tenant=$1", tenant).Scan(&n))
	if conflicts.Load() != 4900 {
		t.Errorf("unresolved requests: %d", 4900-conflicts.Load())
	}
	if n != 100 {
		t.Errorf("unexpected events %d", n)
	}
	t.Logf("100 x 50: events=%d conflicts=%d retryable=%d retries exhausted=%d", n, conflicts.Load(), retries.Load(), 4900-conflicts.Load())
}
