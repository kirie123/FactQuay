package server

import "time"

// dealBrief only exposes an explicit projection. Notes are untrusted user content.
// Separate counts from display limits so an omitted row cannot imply a missing role.
func (q *request) dealBrief(id string) M {
	// Writers lock the opportunity before modifying its participants or activities.
	var d record
	check(q.row("select id,collection,revision,owner,state,data from objects where id=$1 for share", id).Scan(&d.ID, &d.Collection, &d.Revision, &d.Owner, &d.State, &d.Data))
	require(d.Collection == "opportunities")
	now := time.Now().UTC()
	out := M{"id": d.ID, "title": d.Data.Str("title"), "revision": d.Revision, "state": d.State, "owner": d.Owner, "stage": d.Data.Str("stage"), "next_action": d.Data.Str("next_action"), "next_action_at": d.Data.Str("next_action_at"), "as_of": now.Format(time.RFC3339)}
	flags := []string{}
	if c := d.Data.Str("company_id"); c != "" {
		company := q.get(c, false)
		require(company.Collection == "companies")
		out["company"] = M{"id": c, "title": company.Data.Str("title")}
	} else {
		flags = append(flags, "company_missing")
	}
	rows, err := q.tx.Query(q, `select r.id, c.id, left(c.data->>'title',96),r.data->>'role',left(r.data->>'source_ref',120),
 count(*) over(), bool_or(r.data->>'role'='decision') over()
 from objects r join objects c on (c.tenant,c.domain,c.id)=(r.tenant,r.domain,r.data->>'contact_id')
 where r.collection='participants' and r.state='open' and r.data->>'parent'=$1
 and c.collection='contacts' and c.state='open' and c.data->>'parent'=$2
 and coalesce(c.data->>'from','')<=$3 and coalesce(nullif(c.data->>'until',''),'9999-12-31')>=$3
 order by r.id limit 10`, id, d.Data.Str("company_id"), now.Format(time.DateOnly))
	check(err)
	defer rows.Close()
	people := []M{}
	var total int
	var decision bool
	for rows.Next() {
		var link, contact, name, role, ref string
		check(rows.Scan(&link, &contact, &name, &role, &ref, &total, &decision))
		people = append(people, M{"link_id": link, "contact_id": contact, "name": name, "role": role, "source_ref": ref})
	}
	check(rows.Err())
	rows.Close()
	out["participants"], out["participant_count"], out["participants_truncated"] = people, total, total > len(people)
	if !decision {
		flags = append(flags, "decision_role_unconfirmed")
	}
	var latest, reply *time.Time
	check(q.row(`select max((data->>'occurred_at')::timestamptz) filter(where data->>'direction'='outbound'),
 max((data->>'occurred_at')::timestamptz) filter(where data->>'direction'='customer')
 from objects where collection='activities' and data->>'parent'=$1`, id).Scan(&latest, &reply))
	out["last_customer_at"], out["last_outbound_at"] = reply, latest
	if reply == nil {
		flags = append(flags, "customer_response_unrecorded")
	}
	if latest != nil && (reply == nil || latest.After(*reply)) {
		flags = append(flags, "awaiting_response")
	}
	notes := []M{}
	rows, err = q.tx.Query(q, `select id,coalesce(data->>'direction','unspecified'),coalesce(data->>'source_ref',''),coalesce(data->>'occurred_at',''),left(data->>'note',240) from objects where collection='activities' and data->>'parent'=$1 order by coalesce((data->>'occurred_at')::timestamptz,updated) desc,id limit 6`, id)
	check(err)
	defer rows.Close()
	for rows.Next() {
		var key, direction, ref, at, note string
		check(rows.Scan(&key, &direction, &ref, &at, &note))
		notes = append(notes, M{"id": key, "direction": direction, "source_ref": ref, "occurred_at": at, "excerpt": note})
	}
	check(rows.Err())
	out["activities_truncated"] = len(notes) > 5
	if len(notes) > 5 {
		notes = notes[:5]
	}
	out["activities"] = notes
	due, err := time.Parse(time.RFC3339, d.Data.Str("next_action_at"))
	if d.Data.Str("next_action") == "" || err != nil {
		flags = append(flags, "plan_missing")
	} else if due.Before(now) {
		flags = append(flags, "plan_overdue")
	}
	if d.Data["needs_review"] == true {
		flags = append(flags, "evidence_changed")
	}
	if d.State != "open" {
		flags = []string{}
	}
	out["flags"] = flags
	return out
}
