package main

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strconv"
	"time"
)

func integer(v any) int { n, e := strconv.Atoi(toText(v)); require(e == nil && n >= 0); return n }
func (q *request) scan(r *http.Request, p []string) M {
	in := q.input
	w := in.str("watch_id")
	if p[1] == "watches" && len(p) >= 3 && r.Method == "GET" {
		q.allow("sales", "analyst", "engineer", "manager")
		w = p[2]
		var checkpt, budget, n, gaps int
		var last *time.Time
		check(q.row("select checkpoint,remaining,last_ok from watches where id=$1", w).Scan(&checkpt, &budget, &last))
		check(q.row("select count(*) filter(where state in ('ready','leased')),count(*) filter(where state='failed') from extracts where watch_id=$1", w).Scan(&n, &gaps))
		out := M{"watch_id": w, "checkpoint_version": checkpt, "last_success": last, "remaining": budget, "pending": n, "failed": gaps}
		if len(p) == 3 || len(p) == 4 && p[3] == "health" {
			return out
		}
		if len(p) == 4 && p[3] == "digest" {
			var ids []string
			check(q.row("select array(select observation from extracts where watch_id=$1 and state='done' order by created desc,id limit 20)", w).Scan(&ids))
			out["recent_observations"] = ids
			return out
		}
	}
	if q.op == "POST /v1/watches" {
		q.allow("manager")
		require(safeID.MatchString(w) && safeID.MatchString(in.str("collector")))
		q.exec("insert into watches(tenant,domain,id,collector) values($1,$2,$3,$4)", q.tenant, q.domain, w, in.str("collector"))
		return M{"watch_id": w}
	}
	if p[1] == "extractions" {
		return q.extract(r, p)
	}
	q.allow("collector")
	var generation, version, left int
	var lease, cursor string
	var live bool
	check(q.row("select generation,checkpoint,remaining,lease_id,cursor_value,expires>clock_timestamp() from watches where id=$1 and collector=$2 for update", w, q.actor).Scan(&generation, &version, &left, &lease, &cursor, &live))
	claim := q.op == "POST /v1/leases"
	if claim {
		if live {
			fail(409, "LEASE_BUSY")
		}
		generation++
		lease = uid()
	} else if !live || generation != integer(in["generation"]) || lease != in.str("lease_id") {
		fail(409, "LEASE_LOST")
	}
	if claim || len(p) == 4 && p[1] == "leases" && p[2] == lease && p[3] == "renew" && r.Method == "POST" {
		var until time.Time
		check(q.row("update watches set generation=$2,lease_id=$3,expires=clock_timestamp()+interval '60 seconds' where id=$1 returning expires", w, generation, lease).Scan(&until))
		return M{"lease_id": lease, "generation": generation, "checkpoint_version": version, "resume_from": cursor, "expires_at": until, "remaining": left}
	}
	if q.op != "POST /v1/ingest-batches" {
		fail(404, "NOT_FOUND")
	}
	if version != integer(in["checkpoint_version"]) || cursor != in.str("from") {
		fail(409, "VERSION_CONFLICT")
	}
	items, ok := in["items"].([]any)
	next := in.str("next")
	require(ok && len(items) <= 100 && next != "" && len(next) <= 1024 && cursor != next && in["parsed"] == true)
	if left < len(items) {
		fail(429, "RATE_LIMITED")
	}
	added := 0
	for _, item := range items {
		v := object(item)
		key := v.str("external_id")
		excerpt := v.str("excerpt")
		rev := integer(v["version"])
		require(rev > 0 && key != "" && len(key) <= 256 && excerpt != "" && len(excerpt) <= 4096)
		var old int
		var text string
		e := q.row("select version,excerpt from extracts where watch_id=$1 and external_id=$2 order by version desc limit 1", w, key).Scan(&old, &text)
		if !errors.Is(e, pgx.ErrNoRows) {
			check(e)
		}
		if rev == old && text != excerpt {
			fail(409, "VERSION_CONFLICT")
		}
		if rev <= old {
			continue
		}
		q.exec("insert into extracts(tenant,domain,id,watch_id,external_id,version,excerpt) values($1,$2,$3,$4,$5,$6,$7)", q.tenant, q.domain, uid(), w, key, rev, excerpt)
		added++
	}
	var pending int
	check(q.row("select count(*) from extracts where state in ('ready','leased')").Scan(&pending))
	if pending > 20000 {
		fail(429, "RATE_LIMITED")
	}
	err := q.row("update watches set checkpoint=checkpoint+1,cursor_value=$2,last_ok=now(),remaining=remaining-$3 where id=$1 and expires>clock_timestamp() returning checkpoint", w, next, len(items)).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(409, "LEASE_LOST")
	}
	check(err)
	return M{"batch_id": uid(), "checkpoint_version": version, "added": added}
}

func (q *request) extract(r *http.Request, p []string) M {
	q.allow("extractor")
	in := q.input
	if q.op == "POST /v1/extractions/claim" {
		var id, text string
		var gen int
		var until time.Time
		e := q.row("with picked as (select id from extracts where watch_id=$1 and (state='ready' or (state='leased' and expires<=clock_timestamp())) order by created,id limit 1 for update skip locked) update extracts set actor=$2, state='leased',generation=generation+1,expires=clock_timestamp()+interval '60 seconds' where id in (select id from picked) returning id,generation,excerpt,expires", in.str("watch_id"), q.actor).Scan(&id, &gen, &text, &until)
		if errors.Is(e, pgx.ErrNoRows) {
			return M{"status": "empty"}
		}
		check(e)
		return M{"extraction_id": id, "generation": gen, "excerpt": text, "expires_at": until}
	}
	if len(p) != 4 || r.Method != "POST" {
		fail(404, "NOT_FOUND")
	}
	var text, w, external string
	var version int
	err := q.row("select excerpt,watch_id,external_id,version from extracts where id=$1 and actor=$2 and generation=$3 and state='leased' and expires>clock_timestamp() for update", p[2], q.actor, integer(in["generation"])).Scan(&text, &w, &external, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(409, "LEASE_LOST")
	}
	check(err)
	if p[3] == "renew" {
		var until time.Time
		check(q.row("update extracts set expires=clock_timestamp()+interval '60 seconds' where id=$1 returning expires", p[2]).Scan(&until))
		return M{"expires_at": until}
	}
	require(p[3] == "results")
	state := in.str("status")
	require(state == "done" || state == "failed" || state == "retry")
	if state == "retry" {
		state = "ready"
		if integer(in["generation"]) >= 5 {
			state = "failed"
		}
	}
	obs := ""
	if state == "done" {
		q.exec("select id from watches where id=$1 for share", w)
		var stale bool
		check(q.row("select exists(select from extracts where watch_id=$1 and external_id=$2 and version>$3)", w, external, version).Scan(&stale))
		if stale {
			state = "superseded"
		} else {
			obs = q.save(record{Collection: "observations", State: "pending_review", Owner: q.actor, Data: M{"excerpt": text, "source_version_id": p[2], "watch_id": w, "locator": in.str("locator"), "inference": in.str("inference")}}, "observation.submitted").ID
		}
	}
	q.exec("update extracts set state=$2,observation=$3 where id=$1", p[2], state, obs)
	return M{"status": state, "observation_id": obs}
}
