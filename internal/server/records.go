package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type record struct {
	ID         string `json:"id"`
	Collection string `json:"collection"`
	Revision   int    `json:"revision"`
	Owner      string `json:"owner"`
	State      string `json:"state"`
	Data       M      `json:"data"`
}

func (q *request) get(id string, lock bool) record {
	var v record
	suffix := ""
	if lock {
		suffix = " for update"
	}
	check(q.row("select id,collection,revision,owner,state,data from objects where id=$1"+suffix, id).Scan(&v.ID, &v.Collection, &v.Revision, &v.Owner, &v.State, &v.Data))
	return v
}

func (q *request) save(v record, kind string) record {
	if v.ID == "" {
		v.ID = uid()
	}
	if v.State == "" {
		v.State = "open"
	}
	raw, e := json.Marshal(v.Data)
	check(e)
	if len(raw) > 32768 {
		fail(413, "PAYLOAD_TOO_LARGE")
	}
	if v.Revision == 0 {
		q.exec("insert into objects(tenant,domain,id,collection,owner,state,data) values($1,$2,$3,$4,$5,$6,$7)", q.tenant, q.domain, v.ID, v.Collection, v.Owner, v.State, v.Data)
	} else {
		q.exec("update objects set revision=revision+1,data=$2,owner=$3,state=$4,updated=clock_timestamp() where id=$1 and revision=$5", v.ID, v.Data, v.Owner, v.State, v.Revision)
	}
	v.Revision++
	q.exec("insert into versions values($1,$2,$3,$4,$5)", q.tenant, q.domain, v.ID, v.Revision, v)
	q.pending = append(q.pending, change{v.ID, v.Revision, kind})
	return v
}

type change struct {
	id       string
	revision int
	kind     string
}

func (q *request) flush() {
	if len(q.pending) == 0 {
		return
	}
	var head int64
	check(q.row("insert into stream_heads(id,head) values($1,$2) on conflict(id) do update set head=stream_heads.head+excluded.head returning head", q.tenant, len(q.pending)).Scan(&head))
	for i, c := range q.pending {
		q.exec("insert into events(tenant,domain,pos,id,revision,kind) values($1,$2,$3,$4,$5,$6)", q.tenant, q.domain, head-int64(len(q.pending)-i-1), c.id, c.revision, c.kind)
	}
}

func (q *request) route(r *http.Request) M {
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(p) < 2 || p[0] != "v1" {
		fail(404, "NOT_FOUND")
	}
	in := q.input
	if q.op == "GET /v1/context" {
		return M{"tenant": q.tenant, "domain": q.domain, "actor": q.actor, "role": q.role, "sponsor": q.sponsor, "purpose": q.purpose, "personal": q.personal, "external_crm": q.externalCRM}
	}
	if q.op == "POST /v1/records/aggregate" {
		q.allow("manager")
		c := in.Str("collection")
		_, ok := collections[c]
		require(ok)
		group := "state"
		if c == "opportunities" && in.Str("group_by") == "stage" {
			group = "coalesce(data->>'stage','unknown')"
		} else if in.Str("group_by") != "state" {
			fail(403, "FORBIDDEN")
		}
		rows, e := q.tx.Query(q, "select "+group+",count(*) from objects where collection=$1 group by 1 having count(*)>=3 order by 1", c)
		check(e)
		defer rows.Close()
		counts := M{}
		for rows.Next() {
			var state string
			var n int
			check(rows.Scan(&state, &n))
			counts[state] = n
		}
		check(rows.Err())
		return M{"counts": counts, "minimum_group_size": 3}
	}
	switch p[1] {
	case "jobs":
		return q.jobs(r, p)
	case "snapshots", "subscriptions", "changes", "actions":
		return q.syncAPI(r, p)
	case "watches", "leases", "ingest-batches", "extractions":
		return q.scan(r, p)
	}
	q.allow("sales", "manager", "engineer", "analyst")
	if len(p) == 4 && p[1] == "opportunities" && p[3] == "brief" && r.Method == "GET" {
		return q.dealBrief(p[2])
	}
	if len(p) == 3 && p[1] == "receipts" && r.Method == "GET" {
		var m M
		check(q.row("select response from receipts where actor=$1 and id::text=$2", q.actor, p[2]).Scan(&m))
		return m
	}
	if p[1] == "collections" || p[1] == "queues" || q.op == "POST /v1/records/search" || (len(p) == 4 && p[1] == "records" && p[3] == "edges") {
		return q.query(r, p)
	}
	if len(p) > 1 && (p[1] == "observations" || p[1] == "proposals" || p[1] == "claims") {
		return q.workflow(r, p)
	}
	if len(p) >= 3 && p[1] == "records" {
		if len(p) == 3 && r.Method == "GET" {
			v := q.get(p[2], false)
			if q.role != "manager" {
				delete(v.Data, "amount")
			}
			return M{"record": q.visible(v)}
		}
		if len(p) == 4 && r.Method == "POST" && p[3] == "activities" {
			q.allow("manager", "sales", "engineer")
			v := q.get(p[2], true)
			require(v.State == "open" && in.Str("note") != "")
			return M{"activity": q.save(record{Collection: "activities", Owner: q.actor, Data: M{"parent": v.ID, "note": in.Str("note")}}, "activity.created")}
		}
		q.allow("sales", "manager")
		v := q.get(p[2], true)
		require(v.State == "open" && (v.Collection == "candidates" || v.Collection == "opportunities"))
		if q.externalCRM && v.Collection == "opportunities" {
			fail(403, "EXTERNAL_AUTHORITY")
		}
		if fmt.Sprint(in["revision"]) != fmt.Sprint(v.Revision) {
			fail(409, "VERSION_CONFLICT")
		}
		switch {
		case len(p) == 4 && r.Method == "POST" && p[3] == "assignments":
			if v.Owner != "" {
				fail(409, "ALREADY_ASSIGNED")
			}
			v.Owner = q.actor
		case len(p) == 4 && r.Method == "POST" && p[3] == "transfers":
			q.allow("manager")
			require(v.Owner == in.Str("previous_owner"))
			v.Owner = in.Str("owner")
			var ok bool
			check(q.row("select exists(select 1 from identities where tenant=$1 and domain=$2 and actor=$3 and not revoked and expires>now() and kind in ('manager','sales'))", q.tenant, q.domain, v.Owner).Scan(&ok))
			require(ok)
		case len(p) == 3 && r.Method == "PATCH":
			if v.Owner != q.actor {
				q.allow("manager")
			}
			require(in.Str("title") != "")
			v.Data["title"] = in.Str("title")
		default:
			fail(404, "NOT_FOUND")
		}
		v = q.save(v, "record.updated")
		if q.role != "manager" {
			delete(v.Data, "amount")
		}
		return M{"record": q.visible(v)}
	}
	fail(404, "NOT_FOUND")
	return nil
}
