package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// execute returns only after the business update, receipt, audit and events commit together.
func (s *service) execute(q *request, r *http.Request, digest []byte) M {
	ctx := q.Context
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
	q.exec("insert into audit(tenant,domain,actor,op,request_id,status) values($1,$2,$3,$4,$5,$6)", q.tenant, q.domain, q.actor, q.op, q.rid, q.status)
	q.flush()
	encoded, e := json.Marshal(out)
	check(e)
	if len(encoded) > 512<<10 {
		fail(413, "PAYLOAD_TOO_LARGE")
	}
	check(tx.Commit(ctx))
	return out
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
