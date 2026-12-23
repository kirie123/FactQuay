package main

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
)

func (q *request) syncAPI(r *http.Request, p []string) M {
	q.allow("consumer")
	in := q.input
	if len(p) >= 3 && p[1] == "actions" {
		require(safeID.MatchString(p[2]))
		if len(p) == 4 && r.Method == "POST" && p[3] == "receipts" {
			require(in.str("external_id") != "" && len(in.str("external_id")) <= 128)
			q.exec("insert into actions values($1,$2,$3,$4,$5) on conflict do nothing", q.tenant, q.domain, p[2], q.actor, M{"external_id": in.str("external_id")})
		} else if len(p) != 3 || r.Method != "GET" {
			fail(404, "NOT_FOUND")
		}
		var out M
		check(q.row("select result from actions where actor=$1 and id=$2", q.actor, p[2]).Scan(&out))
		if r.Method == "POST" && in.str("external_id") != out.str("external_id") {
			fail(409, "KEY_REUSED")
		}
		return out
	}
	if q.op == "POST /v1/snapshots" {
		c := in.str("collection")
		_, ok := collections[c]
		require(ok)
		id := uid()
		// One statement gives the manifest and its starting position the same MVCC snapshot.
		result, e := q.tx.Exec(q, `with sub as (
 insert into subscriptions(tenant,domain,id,actor,collection,position,policy)
 select $1,$2,$3,$4,$5,coalesce((select head from stream_heads where id=$1),0),policy from tenants where id=$1 returning id)
 insert into manifests select $1,$2,sub.id,o.id,o.revision from objects o cross join sub where collection=$5 limit 100001`, q.tenant, q.domain, id, q.actor, c)
		check(e)
		if result.RowsAffected() > 100000 {
			fail(413, "PAYLOAD_TOO_LARGE")
		}
		return M{"snapshot_id": id, "subscription_id": id, "watermark": id, "count": result.RowsAffected(), "expires_in": 900}
	}
	id := r.URL.Query().Get("subscription")
	if len(p) == 4 {
		id = p[2]
	}
	var c, after string
	var ready, fresh bool
	var pos int64
	var token, previous *string
	var end *int64
	err := q.row(`select collection,position,snapshot_cursor,snapshot_ready,page_token,page_end,previous_token,created>now()-interval '15 minutes' from subscriptions s where id=$1 and actor=$2 and policy=(select policy from tenants t where t.id=s.tenant) for update`, id, q.actor).Scan(&c, &pos, &after, &ready, &token, &end, &previous, &fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(410, "CURSOR_EXPIRED")
	}
	check(err)
	if len(p) == 4 && p[1] == "snapshots" && p[3] == "pages" && r.Method == "GET" {
		if !fresh {
			fail(410, "CURSOR_EXPIRED")
		}
		cursor := r.URL.Query().Get("cursor")
		if cursor > after {
			fail(409, "VERSION_CONFLICT")
		}
		rows, e := q.tx.Query(q, `select v.body from manifests m join versions v using(tenant,domain,id,revision) where subscription=$1 and m.id>$2 order by m.id limit 11`, id, cursor)
		check(e)
		defer rows.Close()
		list := []record{}
		next := ""
		for rows.Next() {
			if len(list) == 10 {
				next = list[9].ID
				break
			}
			var v record
			check(rows.Scan(&v))
			delete(v.Data, "amount")
			list = append(list, v)
		}
		check(rows.Err())
		rows.Close()
		if cursor == after && !ready {
			q.exec("update subscriptions set snapshot_cursor=$2,snapshot_ready=$3 where id=$1", id, next, next == "")
		}
		return M{"items": list, "next_cursor": next}
	}
	if !ready {
		fail(409, "SNAPSHOT_PENDING")
	}
	if len(p) == 4 && p[1] == "subscriptions" && p[3] == "acks" && r.Method == "POST" {
		key := in.str("page_receipt")
		if previous != nil && *previous == key {
			return M{"status": "acknowledged"}
		}
		if token == nil || *token != key {
			fail(409, "ACK_CONFLICT")
		}
		q.exec("update subscriptions set position=page_end,previous_token=page_token,page_token=null,page_end=null where id=$1", id)
		return M{"status": "acknowledged"}
	}
	if q.op != "GET /v1/changes" {
		fail(404, "NOT_FOUND")
	}
	var items []M
	rows, e := q.tx.Query(q, `select e.pos,e.event_id::text,e.id,e.revision,e.kind,o.collection from events e join objects o using(tenant,domain,id) where e.pos>$1 and ($2::bigint is null or e.pos<=$2) order by pos limit 100`, pos, end)
	check(e)
	defer rows.Close()
	items = []M{}
	last := pos
	for rows.Next() {
		var eventID, objectID, kind, col string
		var rev int
		check(rows.Scan(&last, &eventID, &objectID, &rev, &kind, &col))
		if col == c {
			items = append(items, M{"event_id": eventID, "id": objectID, "revision": rev, "kind": kind})
		}
	}
	check(rows.Err())
	rows.Close()
	if token == nil && last > pos {
		t := uid()
		token = &t
		q.exec("update subscriptions set page_token=$2,page_end=$3 where id=$1", id, t, last)
	}
	return M{"events": items, "page_receipt": token, "next_cursor": id, "has_more": last > pos}
}
