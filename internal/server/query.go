package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

var collections = map[string][]string{
	"companies":     {"title", "jurisdiction", "registration"},
	"contacts":      {"title", "parent", "from", "until"},
	"payments":      {"title", "parent", "paid_on"},
	"candidates":    {"title", "project", "observation", "result"},
	"participants":  {"title", "parent", "company_id", "contact_id", "role", "source_ref", "end_ref"},
	"opportunities": {"stage", "company_id", "project_ref", "title", "project", "parent", "next_action", "next_action_at"},
	"observations":  {"excerpt", "source_version_id", "watch_id", "locator", "parent"},
	"activities":    {"title", "parent", "note", "direction", "source_ref", "occurred_at"},
	"proposals":     {"title", "parent", "inference", "counterevidence", "result"},
	"hypotheses":    {"title", "next_action", "next_action_at"},
	"suggestions":   {"title", "parent"},
	"exceptions":    {"title", "next_action"},
}

func init() {
	for _, t := range templates {
		collections[t.Collection] = t.Fields
	}
}

func (q *request) query(r *http.Request, p []string) M {
	in := q.input
	count := 20
	cursor := r.URL.Query().Get("cursor")
	collection := ""
	cond := "true"
	args := []any{}
	bind := func(x any) string { args = append(args, x); return "$" + strconv.Itoa(len(args)) }
	switch {
	case q.op == "GET /v1/collections":
		return M{"collections": collections, "templates": templates}
	case len(p) == 4 && p[1] == "collections" && p[3] == "schema" && r.Method == "GET":
		fields, ok := collections[p[2]]
		if !ok {
			fail(404, "NOT_FOUND")
		}
		out := M{"collection": p[2], "fields": fields, "schema_version": 1}
		if p[2] == "opportunities" || p[2] == "companies" {
			actions := map[string][]string{}
			if !q.externalCRM && q.role != "engineer" {
				for name, keys := range dealCommands {
					if (p[2] == "companies") == (name == "opportunity.create") {
						actions[name] = append([]string{"title"}, keys...)
					}
				}
			}
			out["proposal_fields"] = actions
			out["schema_version"] = 2
		}
		return out
	case len(p) == 4 && p[1] == "records" && p[3] == "edges" && r.Method == "GET":
		v := q.get(p[2], false)
		cond = "(data->>'parent'=" + bind(v.ID) + " or id=nullif(" + bind(v.Data.Str("parent")) + "::text,'') or data->>'company_id'=" + bind(v.ID) + " or data->>'contact_id'=" + bind(v.ID) + " or id=" + bind(v.Data.Str("company_id")) + " or id=" + bind(v.Data.Str("contact_id")) + ")"
	case len(p) == 3 && p[1] == "queues" && r.Method == "GET":
		switch p[2] {
		case "mine":
			cond = "owner=" + bind(q.actor) + " and state='open' and collection in ('opportunities','candidates')"
		case "unassigned":
			cond = "owner='' and state='open' and collection='candidates'"
		case "review":
			q.allow("manager", "engineer")
			cond = "state='pending_review' and collection='observations'"
			if q.role == "manager" {
				cond = "state='pending_review' and (collection='observations' or (collection='proposals' and ((owner<>" + bind(q.actor) + " and coalesce(data->>'sponsor','')<>" + bind(q.actor) + ") or (" + bind(q.personal) + "::boolean and data->>'kind' in ('hypothesis.create','candidate.convert','candidate.suggest')))))"
			}
		case "needs_evidence":
			cond = "state='needs_evidence' and owner=" + bind(q.actor)
		case "overdue":
			cond = "collection='opportunities' and state='open' and (data->>'next_action_at')::timestamptz<now()"
		case "handover":
			q.allow("manager")
			cond = "state='open' and owner<>'' and collection in ('opportunities','candidates') and not exists(select from identities i where i.tenant=objects.tenant and i.domain=objects.domain and i.actor=objects.owner and not revoked and expires>now())"
		default:
			fail(404, "NOT_FOUND")
		}
	case q.op == "POST /v1/records/search":
		collection = in.Str("collection")
		_, ok := collections[collection]
		require(ok)
		cond = "collection=" + bind(collection)
		cursor = in.Str("cursor")
		if _, ok := in["limit"]; ok {
			n, e := strconv.Atoi(toText(in["limit"]))
			require(e == nil && n > 0 && n <= 100)
			count = n
		}
		if f, ok := in["eq"]; ok {
			filters := object(f)
			require(len(filters) <= 8)
			for k, v := range filters {
				s, ok := v.(string)
				require(ok)
				switch k {
				case "owner", "id", "state":
					cond += " and " + k + "=" + bind(s)
				case "title", "parent", "watch_id", "stage", "company_id", "contact_id", "role", "direction", "project_ref":
					cond += " and data->>'" + k + "'=" + bind(s)
				case "notice":
					cond += " and data->'identity'->>'notice'=" + bind(s)
				default:
					fail(403, "FORBIDDEN")
				}
			}
		}
	default:
		fail(404, "NOT_FOUND")
	}
	if requested, ok := in["fields"]; ok {
		fields, ok := requested.([]any)
		require(ok && len(fields) > 0 && len(fields) <= 32)
		for _, field := range fields {
			switch field {
			case "id", "collection", "owner", "state", "title", "revision", "stage", "company_id", "next_action", "next_action_at", "contact_id", "role":
			default:
				fail(403, "FORBIDDEN")
			}
		}
	}
	var signature M = M{}
	for k, v := range in {
		if k != "cursor" {
			signature[k] = v
		}
	}
	serialized, e := json.Marshal(signature)
	check(e)
	digest := hash(q.op + string(serialized))
	if cursor != "" {
		var from string
		e := q.row("select after_id from cursors where actor=$1 and id=$2 and query_hash=$3 and expires>clock_timestamp() and policy=(select policy from tenants where id=$4)", q.actor, cursor, digest, q.tenant).Scan(&from)
		if e != nil {
			fail(410, "CURSOR_EXPIRED")
		}
		cursor = from
	}
	sql := "select id,collection,revision,owner,state,left(coalesce(data->>'title',data->>'excerpt',data->>'note',''),128),coalesce(data->>'stage',''),coalesce(data->>'company_id',''),left(coalesce(data->>'next_action',''),128),left(coalesce(data->>'next_action_at',''),64),coalesce(data->>'contact_id',''),coalesce(data->>'role','') from objects where " + cond + " and id>" + bind(cursor) + " order by id limit " + bind(count+1)
	rows, e := q.tx.Query(q, sql, args...)
	check(e)
	defer rows.Close()
	items := []M{}
	next := ""
	for rows.Next() {
		if len(items) == count {
			next = items[count-1].Str("id")
			break
		}
		var id, c, owner, state, title string
		var rev int
		var stage, company, action, due, contact, role string
		check(rows.Scan(&id, &c, &rev, &owner, &state, &title, &stage, &company, &action, &due, &contact, &role))
		item := M{"id": id, "collection": c, "owner": owner, "state": state, "title": title, "revision": rev}
		if c == "opportunities" || c == "participants" || in["fields"] != nil {
			item["stage"] = stage
			item["company_id"] = company
			item["next_action"] = action
			item["next_action_at"] = due
			item["contact_id"] = contact
			item["role"] = role
		}
		if fields, ok := in["fields"]; ok {
			list, ok := fields.([]any)
			require(ok && len(list) <= 32)
			selected := M{}
			for _, f := range list {
				k, ok := f.(string)
				require(ok)
				v, ok := item[k]
				if !ok {
					fail(403, "FORBIDDEN")
				}
				selected[k] = v
			}
			item = selected
			item["id"] = id
		}
		items = append(items, item)
	}
	check(rows.Err())
	rows.Close()
	if next != "" {
		key := uid()
		q.exec("insert into cursors select $1,$2,$3,$4,$5,$6,policy,now()+interval '15 minutes' from tenants where id=$1", q.tenant, q.domain, q.actor, key, digest, next)
		next = key
	}
	return M{"consistency": "live", "items": items, "next_cursor": next, "truncated": next != ""}
}

func toText(v any) string { x, _ := json.Marshal(v); return strings.Trim(string(x), "\"") }
