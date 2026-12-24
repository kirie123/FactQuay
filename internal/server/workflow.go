package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

func object(x any) M { v, ok := x.(map[string]any); require(ok); return M(v) }

func equalRevision(x any, rev int) {
	if fmt.Sprint(x) != fmt.Sprint(rev) {
		fail(409, "VERSION_CONFLICT")
	}
}

func (q *request) workflow(r *http.Request, p []string) M {
	in := q.input
	switch q.op {
	case "POST /v1/observations":
		q.allow("sales", "engineer", "analyst", "manager")
		require(in.Str("source_version_id") != "" && in.Str("excerpt") != "" && len(in.Str("excerpt")) <= 4096)
		q.save(record{Collection: "observations", Owner: q.actor, State: "pending_review", Data: M{"source_version_id": in.Str("source_version_id"), "locator": in.Str("locator"), "excerpt": in.Str("excerpt"), "watch_id": in.Str("watch_id")}}, "observation.submitted")
		q.status = 202
		return M{"status": "accepted", "next_action": "read_authorized_queue"}
	case "POST /v1/proposals/preview", "POST /v1/proposals":
		q.allow("sales", "manager", "analyst")
		kind := in.Str("kind")
		if q.externalCRM && isDealCommand(kind) {
			fail(403, "EXTERNAL_AUTHORITY")
		}
		if q.externalCRM {
			switch kind {
			case "candidate.convert", "opportunity.advance", "payment.record", "company.create", "contact.create":
				fail(403, "EXTERNAL_AUTHORITY")
			}
		}
		values := object(in["values"])
		require(values.Str("title") != "")
		salesKind := kind == "company.create" || kind == "contact.create" || kind == "opportunity.advance" || kind == "payment.record"
		data := M{"kind": kind, "title": values.Str("title"), "values": values, "inference": in.Str("inference"), "counterevidence": in.Str("counterevidence")}
		template, templated := templates[kind]
		if isDealCommand(kind) {
			q.prepareDeal(kind, values, data)
		} else if templated {
			template.validate(values)
		} else {
			for k := range values {
				switch k {
				case "title", "owner_id", "next_action", "next_action_at", "reason":
				case "stage", "amount", "currency", "payment_ref", "paid_on", "contact_detail", "registration", "jurisdiction", "from", "until":
					require(salesKind)
				default:
					fail(422, "INVALID_INPUT")
				}
			}
		}

		switch kind {
		case "company.create", "contact.create", "opportunity.advance", "payment.record":
			q.salesProposal(kind, values, data)
		case "candidate.convert", "candidate.reject", "candidate.suggest":
			target := object(in["target"])
			v := q.get(target.Str("id"), false)
			require(v.Collection == "candidates" && v.State == "open")
			equalRevision(target["revision"], v.Revision)
			data["parent"] = v.ID
			data["baseline"] = v.Revision
			data["evidence"] = v.Data.Str("observation")
			require(data["evidence"] != "")
			if supplied, ok := in["evidence"]; ok {
				refs, ok := supplied.([]any)
				require(ok && len(refs) == 1)
				ref := object(refs[0])
				obs := q.get(v.Data.Str("observation"), false)
				if ref.Str("observation_id") != obs.ID || ref.Str("source_version_id") != obs.Data.Str("source_version_id") {
					fail(409, "STALE_EVIDENCE")
				}
			}
			if kind == "candidate.convert" {
				_, e := time.Parse(time.RFC3339, values.Str("next_action_at"))
				require(e == nil && values.Str("owner_id") != "" && values.Str("next_action") != "")
			}
			if kind == "candidate.reject" {
				require(values.Str("reason") != "")
			}
		default:
			require(isDealCommand(kind) || templated && in.Str("inference") != "")
		}
		if q.op == "POST /v1/proposals/preview" {
			return M{"changes": data, "requires": "manager"}
		}
		if q.sponsor != "" {
			data["sponsor"] = q.sponsor
			data["purpose"] = q.purpose
		}
		data["expires_at"] = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
		prop := q.save(record{Collection: "proposals", Owner: q.actor, State: "pending_review", Data: data}, "proposal.created")
		q.status = 202
		return M{"proposal_id": prop.ID, "proposal_revision": 1, "status": prop.State, "next_action": "await_human"}
	}
	if len(p) == 3 && r.Method == "GET" && p[1] == "proposals" {
		v := q.get(p[2], false)
		require(v.Collection == "proposals")
		return M{"proposal": q.visible(v)}
	}
	if len(p) == 4 && r.Method == "GET" && p[1] == "claims" && p[3] == "evidence" {
		v := q.get(p[2], false)
		require(v.Collection == "observations")
		return M{"evidence": v}
	}
	if len(p) == 4 && r.Method == "POST" {
		if p[1] == "observations" && p[3] == "reviews" {
			return q.reviewObservation(p[2])
		}
		if p[1] == "proposals" && p[3] == "confirmations" {
			q.allow("manager")
			v := q.get(p[2], false)
			require(v.Collection == "proposals")
			equalRevision(in["proposal_revision"], v.Revision)
			decision := in.Str("decision")
			require(decision == "approved" || decision == "rejected" || decision == "needs_evidence")
			code := uid()
			q.exec("insert into approvals select $1,$2,$3,$4,$5,$6,policy,$7,now()+interval '90 seconds' from tenants where id=$1", q.tenant, q.domain, q.actor, v.ID, v.Revision, decision, hash(code))
			return M{"confirmation": code, "proposal": v}
		}
		if p[1] == "proposals" && p[3] == "decisions" {
			return q.decide(p[2])
		}
	}
	fail(404, "NOT_FOUND")
	return nil
}

// Identity components are encoded as a tuple rather than concatenated with a delimiter.
func (q *request) ensureCurrent(observation string) {
	var watch, external string
	var revision int
	err := q.row("select watch_id,external_id,version from extracts where observation=$1", observation).Scan(&watch, &external, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	check(err)
	q.exec("select id from watches where id=$1 for share", watch)
	var newest int
	check(q.row("select max(version) from extracts where watch_id=$1 and external_id=$2", watch, external).Scan(&newest))
	if newest != revision {
		fail(409, "STALE_EVIDENCE")
	}
}

func (q *request) reviewObservation(id string) M {
	q.allow("manager", "engineer")
	in := q.input
	key := []string{}
	for _, k := range []string{"issuer", "notice", "lot", "phase"} {
		v := in.Str(k)
		require(v != "" && len(v) <= 128)
		key = append(key, v)
	}
	raw, e := json.Marshal(key)
	check(e)
	project := string(raw)
	q.ensureCurrent(id)
	q.exec("select pg_advisory_xact_lock(hashtextextended($1,0))", q.tenant+q.domain+project)
	obs := q.get(id, true)
	require(obs.Collection == "observations" && obs.State == "pending_review")
	equalRevision(in["revision"], obs.Revision)
	require(in.Str("title") != "")
	var prev string
	check(q.row("select coalesce((select id from objects where collection='candidates' and data->>'project'=$1),'')", project).Scan(&prev))
	v := record{Collection: "candidates", Data: M{"project": project, "identity": M{"notice": key[1], "issuer": key[0], "lot": key[2], "phase": key[3]}, "title": in.Str("title")}}
	update := prev == ""
	if prev != "" {
		v = q.get(prev, true)
		update = in.Str("replaces") == v.Data.Str("observation")
		if in.Str("replaces") != "" && !update {
			fail(409, "STALE_EVIDENCE")
		}
	}
	if update {
		v.Data["observation"] = obs.ID
		v.Data["title"] = in.Str("title")
		v = q.save(v, "candidate.evidence")
		if id := v.Data.Str("result"); id != "" {
			target := q.get(id, true)
			target.Data["needs_review"] = true
			q.save(target, "evidence.changed")
		}
	}
	obs.Data["parent"] = v.ID
	obs.State = "verified"
	q.save(obs, "observation.verified")
	return M{"candidate_id": v.ID, "revision": v.Revision}
}

func (q *request) decide(id string) M {
	q.allow("manager")
	in := q.input
	pre := q.get(id, false)
	require(pre.Collection == "proposals")
	if in.Str("decision") == "approved" && pre.Data.Str("evidence") != "" {
		q.ensureCurrent(pre.Data.Str("evidence"))
	}
	var source record
	if parent := pre.Data.Str("parent"); parent != "" {
		source = q.get(parent, true)
	}
	prop := q.get(id, true)
	if prop.State != "pending_review" {
		fail(409, "ALREADY_DECIDED")
	}
	equalRevision(in["proposal_revision"], prop.Revision)
	selfAllowed := q.personal && (prop.Data.Str("kind") == "hypothesis.create" || prop.Data.Str("kind") == "candidate.convert" || prop.Data.Str("kind") == "candidate.suggest")
	if !selfAllowed && (prop.Owner == q.actor || prop.Data.Str("sponsor") == q.actor) {
		fail(403, "FORBIDDEN")
	}
	decision := in.Str("decision")
	require(decision == "approved" || decision == "rejected" || decision == "needs_evidence")
	tag, err := q.tx.Exec(q, "delete from approvals where actor=$1 and proposal=$2 and revision=$3 and decision=$4 and token=$5 and expires>clock_timestamp() and policy=(select policy from tenants where id=$6)", q.actor, prop.ID, prop.Revision, decision, hash(in.Str("confirmation")), q.tenant)
	check(err)
	if tag.RowsAffected() != 1 {
		fail(403, "CONFIRMATION_REQUIRED")
	}
	if decision == "approved" {
		var active bool
		check(q.row("select exists(select from effective_members where tenant=$1 and domain=$2 and actor=$3)", q.tenant, q.domain, prop.Owner).Scan(&active))
		if !active {
			fail(403, "FORBIDDEN")
		}
		expires, e := time.Parse(time.RFC3339, prop.Data.Str("expires_at"))
		check(e)
		if time.Now().After(expires) {
			fail(409, "EXPIRED")
		}
		values := object(prop.Data["values"])
		kind := prop.Data.Str("kind")
		if isDealCommand(kind) {
			q.applyDeal(kind, values, source, &prop)
		} else if kind == "company.create" || kind == "contact.create" || kind == "opportunity.advance" || kind == "payment.record" {
			q.applySales(kind, values, &source, &prop)
		} else {
			target := record{Owner: prop.Owner, Data: values}
			if template, ok := templates[kind]; ok {
				template.apply(&target, prop)
			} else {
				if source.Data.Str("observation") != prop.Data.Str("evidence") {
					fail(409, "STALE_EVIDENCE")
				}
				equalRevision(prop.Data["baseline"], source.Revision)
				require(source.State == "open")
				target.Data["parent"] = source.ID
				target.Data["project"] = source.Data.Str("project")
				switch kind {
				case "candidate.convert":
					target.Collection = "opportunities"
					target.Data["stage"] = "discovery"
					target.Owner = values.Str("owner_id")
					var ok bool
					check(q.row("select exists(select from identities where tenant=$1 and domain=$2 and actor=$3 and not revoked and expires>now() and kind in ('sales','manager'))", q.tenant, q.domain, target.Owner).Scan(&ok))
					require(ok)
					source.State = "converted"
				case "candidate.suggest":
					target.Collection = "suggestions"
					source.State = "suggested"
				case "candidate.reject":
					source.State = "rejected"
				default:
					fail(422, "INVALID_INPUT")
				}
			}
			if target.Collection != "" {
				target = q.save(target, target.Collection+".created")
				prop.Data["result"] = target.ID
			}
			if source.ID != "" {
				source.Data["result"] = target.ID
				q.save(source, "candidate.decided")
			}
		}
	}
	prop.State = decision
	prop.Data["decided_by"] = q.actor
	prop.Data["reason"] = in.Str("reason")
	q.save(prop, "proposal.decided")
	return M{"status": decision, "result": prop.Data.Str("result")}
}
