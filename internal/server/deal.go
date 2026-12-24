package server

import (
	"encoding/json"
	"strings"
	"time"
)

// Only the declared fields of a command can become persisted proposal data.
var dealCommands = map[string][]string{
	"opportunity.create": {"project_ref", "owner_id", "next_action", "next_action_at"},
	"opportunity.link":   {"company_id"},
	"participant.add":    {"contact_id", "role", "source_ref"},
	"participant.end":    {"contact_id", "role", "source_ref"},
	"followup.log":       {"direction", "occurred_at", "source_ref", "note", "next_action", "next_action_at"},
	"opportunity.plan":   {"next_action", "next_action_at"},
}

func isDealCommand(kind string) bool { _, ok := dealCommands[kind]; return ok }

func (q *request) prepareDeal(kind string, v, data M) {
	allowed := map[string]bool{"title": true}
	for _, k := range dealCommands[kind] {
		allowed[k] = true
	}
	for k, x := range v {
		str, ok := x.(string)
		require(ok && allowed[k] && strings.TrimSpace(str) != "" && len(str) <= 2048)
	}
	require(len(v.Str("title")) <= 256 && len(v.Str("source_ref")) <= 256)
	ref := object(q.input["target"])
	source := q.get(ref.Str("id"), false)
	equalRevision(ref["revision"], source.Revision)
	data["parent"], data["baseline"] = source.ID, source.Revision
	q.validateDeal(kind, v, source)
	if kind == "opportunity.plan" || kind == "followup.log" && v.Str("next_action") != "" {
		data["previous_plan"] = M{"next_action": source.Data.Str("next_action"), "next_action_at": source.Data.Str("next_action_at")}
	}
}

func (q *request) validateDeal(kind string, v M, s record) {
	require(s.State == "open")
	if kind == "opportunity.create" {
		require(s.Collection == "companies" && validID(v.Str("project_ref")))
		var ok bool
		check(q.row("select exists(select from effective_members where tenant=$1 and domain=$2 and actor=$3 and kind in ('sales','manager'))", q.tenant, q.domain, v.Str("owner_id")).Scan(&ok))
		require(ok)
	} else {
		require(s.Collection == "opportunities")
	}
	if kind == "opportunity.create" || kind == "opportunity.plan" || v.Str("next_action") != "" || v.Str("next_action_at") != "" {
		_, err := time.Parse(time.RFC3339, v.Str("next_action_at"))
		require(err == nil && v.Str("next_action") != "")
	}
	switch kind {
	case "opportunity.link":
		require(s.Data.Str("company_id") == "")
		c := q.get(v.Str("company_id"), false)
		require(c.Collection == "companies" && c.State == "open")
	case "participant.add", "participant.end":
		require(v.Str("source_ref") != "" && s.Data.Str("company_id") != "")
		switch v.Str("role") {
		case "user", "technical", "procurement", "decision", "champion", "finance":
		default:
			fail(422, "INVALID_ROLE")
		}
		c := q.get(v.Str("contact_id"), false)
		require(c.Collection == "contacts" && c.Data.Str("parent") == s.Data.Str("company_id"))
		if kind == "participant.add" {
			require(c.State == "open" && activeContact(c.Data, time.Now()))
		}
	case "followup.log":
		when, err := time.Parse(time.RFC3339, v.Str("occurred_at"))
		require(err == nil && !when.After(time.Now()) && v.Str("note") != "" && v.Str("source_ref") != "")
		switch v.Str("direction") {
		case "customer", "outbound", "internal":
		default:
			fail(422, "INVALID_DIRECTION")
		}
	}
}

func activeContact(d M, now time.Time) bool {
	today := now.UTC().Format(time.DateOnly)
	return d.Str("from") <= today && (d.Str("until") == "" || today <= d.Str("until"))
}

// The caller locked the source record and the pending proposal in the same transaction.
// Recheck ownership eligibility and related records even after a successful preview.
func (q *request) applyDeal(kind string, v M, s record, p *record) {
	equalRevision(p.Data["baseline"], s.Revision)
	q.validateDeal(kind, v, s)
	result := s.ID
	switch kind {
	case "opportunity.create":
		key, _ := json.Marshal([]string{"direct", s.ID, v.Str("project_ref")})
		d := M{"title": v.Str("title"), "company_id": s.ID, "project": string(key), "project_ref": v.Str("project_ref"), "stage": "discovery", "next_action": v.Str("next_action"), "next_action_at": v.Str("next_action_at")}
		result = q.save(record{Collection: "opportunities", Owner: v.Str("owner_id"), Data: d}, "opportunity.created").ID
		p.Data["result"] = result
		return
	case "opportunity.link":
		s.Data["company_id"] = v.Str("company_id")
	case "participant.add":
		d := M{"parent": s.ID, "title": v.Str("title"), "company_id": s.Data.Str("company_id"), "contact_id": v.Str("contact_id"), "role": v.Str("role"), "source_ref": v.Str("source_ref")}
		result = q.save(record{Collection: "participants", Owner: p.Owner, Data: d}, "participant.added").ID
	case "participant.end":
		var id string
		check(q.row("select id from objects where collection='participants' and state='open' and data->>'parent'=$1 and data->>'contact_id'=$2 and data->>'role'=$3 for update", s.ID, v.Str("contact_id"), v.Str("role")).Scan(&id))
		link := q.get(id, false)
		link.State = "ended"
		link.Data["end_ref"] = v.Str("source_ref")
		result = q.save(link, "participant.ended").ID
	case "followup.log":
		d := M{"title": v.Str("title"), "parent": s.ID, "source_ref": v.Str("source_ref"), "direction": v.Str("direction"), "occurred_at": v.Str("occurred_at"), "note": v.Str("note")}
		result = q.save(record{Collection: "activities", Owner: p.Owner, Data: d}, "followup.logged").ID
		if v.Str("next_action") == "" {
			p.Data["result"] = result
			return
		}
	}
	if v.Str("next_action") != "" {
		s.Data["next_action"], s.Data["next_action_at"] = v.Str("next_action"), v.Str("next_action_at")
	}
	q.save(s, kind+".applied")
	p.Data["result"] = result
}
