package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

//go:embed grants.sql
var grants string

func TestRecords(t *testing.T) {
	url := os.Getenv("FQ_TEST_DATABASE")
	if url == "" {
		t.Skip("set FQ_TEST_DATABASE to a disposable Postgres database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	check(err)
	defer admin.Close()
	exec := func(sql string, args ...any) { _, err := admin.Exec(ctx, sql, args...); check(err) }
	exec(schema)
	exec("do $$ begin if not exists(select from pg_roles where rolname='fq_runtime') then create role fq_runtime;end if;end $$")
	exec(grants)
	cfg, err := pgxpool.ParseConfig(url)
	check(err)
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error { _, e := c.Exec(ctx, "set role fq_runtime"); return e }
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer pool.Close()
	s := service{pool, make(chan struct{}, 32)}
	a, b, id := uid(), uid(), uid()
	exec("insert into tenants(id) values($1),($2)", a, b)
	issue := func(tenant, domain, role string) string {
		token := uid()
		exec("insert into identities values($1,$2,$3,$4,$5,now()+interval '1 day',false)", hash(token), tenant, uid(), domain, role)
		return token
	}
	x, y, other, otherDomain := issue(a, "d", "sales"), issue(a, "d", "sales"), issue(b, "d", "sales"), issue(a, "alt", "sales")
	exec("insert into objects(tenant,domain,id,collection,data) values($1,'d',$2,'candidates','{\"title\":\"sample\",\"amount\":12345}')", a, id)
	call := func(token, method, path, key, input string, want ...int) M {
		r := httptest.NewRequest(method, "/v1/"+path, strings.NewReader(input))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out M
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Error(err)
		}
		if strings.Contains(w.Body.String(), "12345") {
			t.Error("amount leaked")
		}
		for _, v := range want {
			if v == w.Code {
				return out
			}
		}
		t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		return out
	}
	path := "records/" + id
	call("bad", "GET", "context", "", "", 401)
	call(x, "GET", path, "", "", 200)
	for _, tok := range []string{other, otherDomain} {
		call(tok, "GET", path, "", "", 404)
	}
	claim := path + "/assignments"
	var wg sync.WaitGroup
	for _, tok := range []string{x, y} {
		wg.Add(1)
		go func() { defer wg.Done(); call(tok, "POST", claim, "same", `{"revision":1}`, 200, 409) }()
	}
	wg.Wait()
	var owner string
	var rev int
	check(admin.QueryRow(ctx, "select owner,revision from objects where tenant=$1 and id=$2", a, id).Scan(&owner, &rev))
	if rev != 2 || owner == "" {
		t.Fatal("expected one winner")
	}
	if call(x, "GET", "context", "", "", 200).str("actor") != owner {
		x, y = y, x
	}
	got := call(x, "POST", claim, "same", `{"revision":1}`, 200)
	call(x, "POST", claim, "same", `{"revision":2}`, 409)
	call(x, "GET", "receipts/"+got.str("receipt_id"), "", "", 200)
	call(y, "GET", "receipts/"+got.str("receipt_id"), "", "", 404)
	call(y, "PATCH", path, "edit", `{"revision":2,"title":"changed"}`, 403)
	call(x, "PATCH", path, "edit", `{"revision":2,"title":"changed"}`, 200)
	call(x, "POST", path+"/activities", "add", `{"note":"contacted"}`, 200)
	call(y, "POST", path+"/activities", "add", `{"note":"checked"}`, 200)
	call(x, "POST", "records/search", "", `{"collection":"candidates"}`, 200)
	var n int
	check(admin.QueryRow(ctx, "select count(*) from events where tenant=$1", a).Scan(&n))
	if n != 4 {
		t.Fatalf("events %d", n)
	}
	exec("update identities set revoked=true where digest=$1", hash(x))
	call(x, "POST", claim, "same", `{"revision":1}`, 401)
}
