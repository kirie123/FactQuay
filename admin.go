package main

import (
	"encoding/hex"
	"time"
)

func validRole(v string) bool {
	switch v {
	case "manager", "sales", "analyst", "engineer", "consumer", "collector", "extractor", "auditor":
		return true
	}
	return false
}

func (q *request) admin() M {
	if q.op == "GET /admin/v1/audit" {
		q.allow("auditor")
		rows, e := q.tx.Query(q, "select actor,op,request_id,status,created from audit order by created desc limit 100")
		check(e)
		defer rows.Close()
		list := []M{}
		for rows.Next() {
			var actor, op, id string
			var n int
			var created time.Time
			check(rows.Scan(&actor, &op, &id, &n, &created))
			list = append(list, M{"actor": actor, "operation": op, "request_id": id, "status": n, "created": created})
		}
		check(rows.Err())
		return M{"events": list}
	}
	q.allow("admin")
	actor := q.input.str("actor")
	require(safeID.MatchString(actor) && actor != q.actor)
	switch q.op {
	case "POST /admin/v1/members":
		role := q.input.str("role")
		require(validRole(role))
		digest, e := hex.DecodeString(q.input.str("digest"))
		require(e == nil && len(digest) == 32)
		ttl := integer(q.input["ttl_minutes"])
		require(ttl > 0 && ttl <= 1440)
		sponsor, purpose := q.input.str("sponsor"), q.input.str("purpose")
		if sponsor != "" {
			require(role == "analyst" && len(purpose) > 0 && len(purpose) <= 256 && ttl <= 60)
			var permitted bool
			check(q.row("select exists(select from effective_members where tenant=$1 and domain=$2 and actor=$3 and sponsor is null and kind in ('sales','manager'))", q.tenant, q.domain, sponsor).Scan(&permitted))
			if !permitted {
				fail(403, "FORBIDDEN")
			}
		}
		tag, e := q.tx.Exec(q, "insert into identities(digest,tenant,actor,domain,kind,expires,revoked,sponsor,purpose) values($1,$2,$3,$4,$5,clock_timestamp()+make_interval(mins=>$6),false,nullif($7::text,''),$8) on conflict do nothing", digest, q.tenant, actor, q.domain, role, ttl, sponsor, purpose)
		check(e)
		if tag.RowsAffected() != 1 {
			fail(409, "IDENTITY_CONFLICT")
		}
	case "POST /admin/v1/revoke":
		tag, e := q.tx.Exec(q, "update identities set revoked=true where tenant=$1 and domain=$2 and actor=$3", q.tenant, q.domain, actor)
		check(e)
		if tag.RowsAffected() != 1 {
			fail(404, "NOT_FOUND")
		}
	default:
		fail(404, "NOT_FOUND")
	}
	q.exec("update tenants set policy=policy+1 where id=$1", q.tenant)
	return M{"actor": actor, "status": "applied"}
}
