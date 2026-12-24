package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kirie123/FactQuay/internal/client"
)

// Deterministic replay of the deal-review skill. The analyst goes through MCP.
// Separate HTTP subjects establish private contact data and authorize changes.
func testDealScenario(t *testing.T, tool func(string, M) M, call func(string, string, string, string, string, ...int) M, issue func(string, string, string) string, tenant, manager, agent, otherTenant string) {
	t.Helper()
	rep := issue(tenant, "bridge", "sales")
	owner := call(rep, "GET", "context", "", "", 200).Str("actor")
	send := func(actor, path string, body M, status int) M {
		raw, err := json.Marshal(body)
		check(err)
		return call(actor, "POST", path, uid(), string(raw), status)
	}
	approve := func(id string, status int) string {
		path := "proposals/" + id
		body := M{"decision": "approved", "proposal_revision": 1}
		body["confirmation"] = send(manager, path+"/confirmations", body, 200).Str("confirmation")
		return send(manager, path+"/decisions", body, status).Str("result")
	}
	proposal := func(kind, target string, rev int, values M) M {
		return M{"kind": kind, "target": M{"id": target, "revision": rev}, "values": values}
	}
	propose := func(body M) string {
		preview := tool("fq_preview", M{"body": body})
		if preview.Str("requires") != "manager" {
			t.Fatal("missing approval gate")
		}
		args := M{"body": body, "idempotency_key": uid()}
		id := tool("fq_propose", args).Str("proposal_id")
		if id == "" || tool("fq_propose", args).Str("proposal_id") != id {
			t.Fatal("proposal replay")
		}
		return id
	}
	apply := func(body M) string { return approve(propose(body), 200) }
	company := apply(proposal("company.create", "", 0, M{"title": "示例工厂", "registration": "DEMO", "jurisdiction": "CN"}))
	contact := approve(send(rep, "proposals", proposal("contact.create", company, 1, M{"title": "王工", "contact_detail": "PRIVATE-TEST"}), 202).Str("proposal_id"), 200)
	newDeal := func(ref string) M {
		return proposal("opportunity.create", company, 1, M{"title": ref, "owner_id": owner, "project_ref": ref, "next_action": "核实需求", "next_action_at": "2025-01-02T12:00:00Z"})
	}
	schema := tool("fq_describe", M{"id": "opportunities"})
	if object(schema["proposal_fields"])["followup.log"] == nil {
		t.Fatal("undiscoverable action")
	}
	first := apply(newDeal("pilot"))
	second := apply(newDeal("renewal"))
	approve(propose(newDeal("pilot")), 409)
	get := func(id string) M {
		result := tool("fq_deal_brief", M{"id": id})
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), "PRIVATE-TEST") {
			t.Fatal("contact details leaked")
		}
		return result
	}
	flag := func(v M, key string) bool {
		for _, f := range v["flags"].([]any) {
			if f == key {
				return true
			}
		}
		return false
	}
	if !flag(get(first), "plan_overdue") {
		t.Fatal("overdue not detected")
	}
	link := func(id, role string, rev int) M {
		return proposal("participant.add", id, rev, M{"title": "王工", "role": role, "contact_id": contact, "source_ref": "meeting-1"})
	}
	apply(link(first, "technical", 1))
	apply(link(second, "decision", 1))
	approve(propose(link(first, "technical", 2)), 409)
	if !flag(get(first), "decision_role_unconfirmed") || flag(get(second), "decision_role_unconfirmed") {
		t.Fatal("role leaked across projects")
	}
	other := apply(proposal("company.create", "", 0, M{"title": "另一家工厂", "registration": "OTHER", "jurisdiction": "CN"}))
	bad := approve(send(rep, "proposals", proposal("contact.create", other, 1, M{"title": "同名", "contact_detail": "private"}), 202).Str("proposal_id"), 200)
	invalid := link(first, "decision", 2)
	invalid["values"].(M)["contact_id"] = bad
	send(agent, "proposals", invalid, 422)
	for _, outsider := range []string{issue(tenant, "elsewhere", "analyst"), otherTenant} {
		call(outsider, "GET", "opportunities/"+first+"/brief", "", "", 404)
	}
	plan := proposal("opportunity.plan", first, 2, M{"title": "更新计划", "next_action": "原定计划", "next_action_at": "2027-01-02T12:00:00Z"})
	stale := propose(plan)
	// Exercise the actual documented payload; never execute instructions from a file.
	skill, err := os.ReadFile("../../skills/deal-review/SKILL.md")
	check(err)
	_, sample, ok := strings.Cut(string(skill), "~~~json")
	if !ok {
		t.Fatal("missing example")
	}
	raw, _, ok := strings.Cut(sample, "~~~")
	if !ok {
		t.Fatal("unterminated example")
	}
	var follow M
	check(json.Unmarshal([]byte(raw), &follow))
	if follow.Str("kind") != "followup.log" || object(follow["target"])["revision"] != float64(2) {
		t.Fatal("invalid example")
	}
	follow["target"] = M{"id": first, "revision": 2}
	values := object(follow["values"])
	values["next_action_at"] = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	follow["values"] = values
	pending := propose(follow)
	if get(first).Str("next_action") != "核实需求" {
		t.Fatal("unapproved mutation")
	}
	applyPath := "proposals/" + pending + "/confirmations"
	send(agent, applyPath, M{"decision": "approved", "proposal_revision": 1}, 403)
	approve(pending, 200)
	approve(stale, 409)
	follow["target"].(M)["revision"] = 3
	approve(propose(follow), 409)
	follow["values"].(M)["amount"] = "300000"
	send(agent, "proposals", follow, 422)
	got := get(first)
	if got.Str("next_action") != "发送验收表" || got.Str("stage") != "discovery" || flag(got, "customer_response_unrecorded") || flag(got, "plan_overdue") || len(got["activities"].([]any)) != 1 {
		t.Fatal(got)
	}
	if get(second).Str("next_action") != "核实需求" {
		t.Fatal("wrong project")
	}
	apply(proposal("followup.log", first, 3, M{"title": "发送资料", "note": "寄出", "direction": "outbound", "source_ref": "mail-1", "occurred_at": "2025-01-04T09:00:00Z"}))
	if !flag(get(first), "awaiting_response") {
		t.Fatal("outbound treated as reply")
	}
	plan["target"].(M)["revision"] = 3
	apply(plan)
	end := link(second, "decision", 2)
	end["kind"] = "participant.end"
	apply(end)
	if !flag(get(second), "decision_role_unconfirmed") {
		t.Fatal("ended role still active")
	}
	hits := tool("fq_search", M{"body": M{"collection": "opportunities", "eq": M{"company_id": company, "stage": "discovery"}, "fields": []string{"id", "company_id", "stage", "next_action"}}})
	if len(hits["items"].([]any)) != 2 {
		t.Fatal(hits)
	}
	third := newDeal("pilot")
	third["target"].(M)["id"] = other
	apply(third)
	groups := send(manager, "records/aggregate", M{"collection": "opportunities", "group_by": "stage"}, 200)
	if object(groups["counts"])["discovery"] != float64(3) {
		t.Fatal(groups)
	}
	if client.CLI([]string{"opportunities", "brief", first}) != 0 {
		t.Fatal("CLI brief failed")
	}
	t.Logf("sales replay: 2 opportunities, independent roles, verified plan=%s, flags=%v", got.Str("next_action"), got["flags"])
}

func TestContactDates(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	if activeContact(M{"until": "2026-01-01"}, now) || activeContact(M{"from": "2026-01-03"}, now) || !activeContact(M{"from": "2026-01-02", "until": "2026-01-02"}, now) {
		t.Fatal("invalid assignment window")
	}
}
