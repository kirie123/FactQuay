package server

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// Jobs are resumable. Each HTTP call performs at most one bounded unit of work.
func (q *request) jobs(r *http.Request, p []string) M {
	q.allow("manager")
	in := q.input
	var policy int64
	check(q.row("select policy from tenants where id=$1", q.tenant).Scan(&policy))
	if q.op == "POST /v1/jobs" {
		kind, c := in.Str("kind"), in.Str("collection")
		_, ok := collections[c]
		require(ok && (kind == "export" || kind == "import" && c == "observations"))
		q.exec("select pg_advisory_xact_lock(hashtextextended($1,0))", q.tenant+" jobs")
		var busy bool
		check(q.row("select exists(select from jobs where state not in ('complete','cancelled') and expires>now() and policy=$1)", policy).Scan(&busy))
		if busy {
			fail(429, "RATE_LIMITED")
		}
		id := uid()
		q.exec("insert into jobs(tenant,domain,id,actor,kind,state,policy,collection,total_bytes,total_parts,total_rows) values($1,$2,$3,$4,$5,'active',$6,$7,0,0,0)", q.tenant, q.domain, id, q.actor, kind, policy, c)
		if kind == "export" {
			tag, e := q.tx.Exec(q, "insert into job_manifest select tenant,domain,$1,id,revision from objects where collection=$2 limit 100001", id, c)
			check(e)
			if tag.RowsAffected() > 100000 {
				fail(413, "PAYLOAD_TOO_LARGE")
			}
		}
		return M{"job_id": id, "status": "active"}
	}
	if len(p) < 3 {
		fail(404, "NOT_FOUND")
	}
	id := p[2]
	var state, kind, c string
	var allowed bool
	check(q.row("select state,kind,collection,expires>clock_timestamp() and policy=$3 from jobs where id=$1 and actor=$2 for update", id, q.actor, policy).Scan(&state, &kind, &c, &allowed))
	if !allowed {
		fail(410, "CURSOR_EXPIRED")
	}
	var parts int
	var size int64
	check(q.row("select total_parts,total_bytes from jobs where id=$1", id).Scan(&parts, &size))
	if len(p) == 3 && r.Method == "GET" {
		return M{"status": state, "kind": kind, "parts": parts, "bytes": size, "collection": c}
	}
	if len(p) != 4 {
		fail(404, "NOT_FOUND")
	}
	if p[3] == "chunks" && r.Method == "GET" {
		require(state == "complete" && kind == "export")
		n, e := strconv.Atoi(r.URL.Query().Get("part"))
		require(e == nil)
		var items []M
		check(q.row("select payload from chunks where job=$1 and part=$2", id, n).Scan(&items))
		return M{"items": items}
	}
	require(r.Method == "POST")
	if state == "complete" || state == "cancelled" {
		fail(409, "ALREADY_DECIDED")
	}
	set := func(next string) { q.exec("update jobs set state=$2 where id=$1", id, next); state = next }
	switch p[3] {
	case "cancel":
		set("cancelled")
		q.exec("delete from chunks where job=$1", id)
	case "chunks":
		require(kind == "import" && state == "active" && integer(in["part"]) == parts)
		items, ok := in["items"].([]any)
		require(ok && len(items) > 0 && len(items) <= 100)
		for _, v := range items {
			item := object(v)
			require(len(item.Str("excerpt")) > 0 && len(item.Str("excerpt")) <= 4096 && item.Str("source_version_id") != "")
			for k := range item {
				require(k == "source_version_id" || k == "locator" || k == "watch_id" || k == "excerpt")
			}
		}
		q.storePart(id, parts, size, items)
	case "preview":
		require(kind == "import" && parts > 0 && state == "active")
		var total, distinct int
		check(q.row("select count(*),count(distinct item) from chunks cross join lateral jsonb_array_elements(payload) item where job=$1", id).Scan(&total, &distinct))
		set("previewed")
		return M{"status": state, "rows": total, "duplicates": total - distinct, "job_id": id}
	case "apply":
		require(kind == "import" && (state == "previewed" || state == "applying"))
		var items []M
		e := q.row("select payload from chunks where job=$1 order by part limit 1", id).Scan(&items)
		check(e)
		q.exec("select pg_advisory_xact_lock(hashtextextended($1,0))", q.tenant+q.domain+"import")
		added := 0
		for _, v := range items {
			var exists bool
			check(q.row("select exists(select from objects where collection='observations' and data->>'source_version_id'=$1::jsonb->>'source_version_id' and data @> $1::jsonb)", v).Scan(&exists))
			if exists {
				continue
			}
			q.save(record{Collection: "observations", State: "pending_review", Owner: q.actor, Data: v}, "observation.imported")
			added++
		}
		q.exec("with consumed as (delete from chunks where job=$1 and part=(select min(part) from chunks where job=$1) returning payload) update jobs set total_parts=total_parts-1,total_rows=total_rows-jsonb_array_length(payload),total_bytes=total_bytes-octet_length(payload::text) from consumed where id=$1", id)
		if parts == 1 {
			set("complete")
		} else {
			set("applying")
		}
		return M{"status": state, "added": added, "remaining": parts - 1}
	case "advance":
		require(kind == "export")
		rows, e := q.tx.Query(q, "select body from job_manifest join versions using(tenant,domain,id,revision) where subscription=$1 order by id limit 10", id)
		check(e)
		data := []any{}
		last := ""
		for rows.Next() {
			var v record
			check(rows.Scan(&v))
			data = append(data, v)
			last = v.ID
		}
		check(rows.Err())
		rows.Close()
		if last != "" {
			q.storePart(id, parts, size, data)
			q.exec("delete from job_manifest where subscription=$1 and id<=$2", id, last)
		}
		if len(data) < 10 {
			set("complete")
		}
	default:
		fail(404, "NOT_FOUND")
	}
	return M{"status": state, "job_id": id}
}

func (q *request) storePart(id string, part int, size int64, items []any) {
	raw, e := json.Marshal(items)
	check(e)
	if size+int64(len(raw)) > 256<<20 || part >= 10000 {
		fail(413, "PAYLOAD_TOO_LARGE")
	}
	var total int64
	var count int
	check(q.row("with stored as (insert into chunks values($1,$2,$3,$4,$5) returning payload) update jobs set total_parts=total_parts+1,total_bytes=total_bytes+octet_length(payload::text),total_rows=total_rows+jsonb_array_length(payload) from stored where id=$3 returning total_bytes,total_rows", q.tenant, q.domain, id, part, items).Scan(&total, &count))
	if total > 256<<20 || count > 100000 {
		fail(413, "PAYLOAD_TOO_LARGE")
	}

}
