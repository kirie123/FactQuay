package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgconn"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed review.html
var reviewPage string

//go:embed schema.sql
var schema string

type M map[string]any

func (m M) str(k string) string { v, _ := m[k].(string); return v }
func uid() string               { return rand.Text() }
func hash(s string) []byte      { v := sha256.Sum256([]byte(s)); return v[:] }

type fault struct {
	status int
	code   string
}

func fail(n int, s string) { panic(fault{n, s}) }
func check(err error) {
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			fail(404, "NOT_FOUND")
		}
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			switch pg.Code {
			case "23505":
				fail(409, "CONFLICT")
			case "22001", "22003", "22007", "22008", "22P02", "22P05", "23514":
				fail(422, "INVALID_INPUT")
			}
		}
		panic(err)
	}
}
func require(b bool) {
	if !b {
		fail(422, "INVALID_INPUT")
	}
}

type request struct {
	personal, externalCRM bool
	sponsor, purpose      string
	pending               []change
	context.Context
	tx                                        pgx.Tx
	tenant, domain, actor, role, op, key, rid string
	input                                     M
	status                                    int
}

func (q *request) allow(roles ...string) {
	for _, v := range roles {
		if v == q.role {
			return
		}
	}
	fail(403, "FORBIDDEN")
}
func (q *request) row(s string, a ...any) pgx.Row { return q.tx.QueryRow(q, s, a...) }
func (q *request) exec(s string, a ...any)        { _, err := q.tx.Exec(q, s, a...); check(err) }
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
		io.WriteString(w, reviewPage)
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
	tx, err := s.db.Begin(ctx)
	check(err)
	q.tx = tx
	defer tx.Rollback(context.Background())
	q.exec("SET LOCAL lock_timeout='250ms'; SET LOCAL statement_timeout='2s'")

	if err = q.row("select tenant from identities where digest=$1", digest).Scan(&q.tenant); errors.Is(err, pgx.ErrNoRows) {
		fail(401, "UNAUTHENTICATED")
	}
	check(err)
	if strings.HasPrefix(r.URL.Path, "/admin/v1/") && r.Method == "POST" {
		check(q.row("select personal,external_crm from tenants where id=$1 for update", q.tenant).Scan(&q.personal, &q.externalCRM))
	} else {
		check(q.row("select personal,external_crm from tenants where id=$1 for share", q.tenant).Scan(&q.personal, &q.externalCRM))
	}
	err = q.row("select domain,actor,kind,coalesce(sponsor,''),purpose from effective_members where digest=$1 and tenant=$2", digest, q.tenant).Scan(&q.domain, &q.actor, &q.role, &q.sponsor, &q.purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(401, "UNAUTHENTICATED")
	}
	check(err)
	q.exec("select set_config('fq.tenant',$1,true),set_config('fq.domain',$2,true)", q.tenant, q.domain)
	write := r.Method != "GET" && q.op != "POST /v1/records/aggregate" && q.op != "POST /v1/records/search" && q.op != "POST /v1/proposals/preview" && !strings.HasSuffix(r.URL.Path, "/confirmations") && !strings.HasSuffix(r.URL.Path, "/confirmations/")
	var out M
	var receipt string
	if write {
		require(len(q.key) > 0 && len(q.key) <= 128)
		raw, err := json.Marshal(q.input)
		check(err)
		h := hash(string(raw))
		q.exec("insert into receipts(tenant,domain,actor,op,key,digest) values($1,$2,$3,$4,$5,$6) on conflict do nothing", q.tenant, q.domain, q.actor, q.op, q.key, h)
		var prior []byte
		check(q.row("select id::text,digest,response,coalesce(status,200) from receipts where actor=$1 and op=$2 and key=$3 for update", q.actor, q.op, q.key).Scan(&receipt, &prior, &out, &q.status))
		if !bytes.Equal(prior, h) {
			fail(409, "KEY_REUSED")
		}
	}
	if out == nil {
		if strings.HasPrefix(r.URL.Path, "/admin/v1/") {
			out = q.admin()
		} else {
			out = q.route(r)
		}
		if write {
			out["receipt_id"] = receipt
			q.exec("update receipts set response=$1,status=$2 where id=$3", out, q.status, receipt)
		}
	}
	var valid bool
	check(q.row("select exists(select from effective_members where digest=$1)", digest).Scan(&valid))
	if !valid {
		fail(401, "UNAUTHENTICATED")
	}
	q.exec("insert into audit(tenant,domain,actor,op,request_id,status) values($1,$2,$3,$4,$5,$6)", q.tenant, q.domain, q.actor, q.op, rid, q.status)
	q.flush()
	encoded, e := json.Marshal(out)
	check(e)
	if len(encoded) > 512<<10 {
		fail(413, "PAYLOAD_TOO_LARGE")
	}
	check(tx.Commit(ctx))
	send(w, q.status, out)
}

// A rejected request has already rolled back. Audit it separately with a bounded deadline.
func (s *service) auditDenied(q *request, status int) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	tx, e := s.db.Begin(ctx)
	if e != nil {
		log.Printf("audit unavailable %s", q.rid)
		return
	}
	defer tx.Rollback(context.Background())
	_, e = tx.Exec(ctx, "select set_config('fq.tenant',$1,true),set_config('fq.domain',$2,true)", q.tenant, q.domain)
	if e == nil {
		_, e = tx.Exec(ctx, "insert into audit(tenant,domain,actor,op,request_id,status) values($1,$2,$3,$4,$5,$6)", q.tenant, q.domain, q.actor, q.op, q.rid, status)
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		log.Printf("audit unavailable %s", q.rid)
	}
}
func main() {
	if len(os.Args) > 1 && os.Args[1] != "init" && os.Args[1] != "rotate" && os.Args[1] != "issue" && os.Args[1] != "migrate" {
		os.Exit(cli(os.Args[1:]))
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("invalid DATABASE_URL")
	}
	defer db.Close()
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "init":
			if len(os.Args) != 4 || !safeID.MatchString(os.Args[2]) {
				log.Fatal("init TENANT personal|team|external")
			}
			mode := os.Args[3]
			if mode != "team" && mode != "personal" && mode != "external" {
				log.Fatal("unknown mode")
			}
			_, err = db.Exec(ctx, "insert into tenants(id,personal,external_crm) values($1,$2,$3)", os.Args[2], mode == "personal", mode == "external")
			check(err)
		case "migrate":
			_, err = db.Exec(ctx, schema)
			check(err)
		case "issue", "rotate":
			if len(os.Args) != 6 {
				log.Fatal("issue TENANT DOMAIN ACTOR ROLE")
			}
			t, d, a, k := os.Args[2], os.Args[3], os.Args[4], os.Args[5]
			if !(validRole(k) || k == "admin") || !safeID.MatchString(a) || !safeID.MatchString(t) || !safeID.MatchString(d) {
				log.Fatal("invalid identity")
			}
			token := uid()
			if os.Args[1] == "rotate" {
				tag, e := db.Exec(ctx, "update identities set digest=$1,expires=now()+interval '24 hours' where tenant=$2 and domain=$3 and actor=$4 and kind=$5 and not revoked and sponsor is null", hash(token), t, d, a, k)
				check(e)
				if tag.RowsAffected() != 1 {
					log.Fatal("no active member")
				}
				fmt.Println(token)
				return
			}
			_, err = db.Exec(ctx, "insert into tenants(id) values($1) on conflict do nothing", t)
			check(err)
			_, err = db.Exec(ctx, "insert into identities values($1,$2,$3,$4,$5,now()+interval '24 hours',false)", hash(token), t, a, d, k)
			check(err)
			fmt.Println(token)
		default:
			log.Fatal("unknown command")
		}
		return
	}
	var elevated bool
	check(db.QueryRow(ctx, "select rolsuper or rolbypassrls from pg_roles where rolname=current_user").Scan(&elevated))
	if elevated {
		log.Fatal("runtime must not bypass RLS")
	}
	listen := os.Getenv("FQ_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:8077"
	}
	srv := http.Server{Addr: listen, Handler: newService(db), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 30 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
