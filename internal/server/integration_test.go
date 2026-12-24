package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	process "os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kirie123/FactQuay/internal/client"
	"github.com/kirie123/FactQuay/internal/postgres"
)

type authTransport string

func (t authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+string(t))
	return http.DefaultTransport.RoundTrip(req)
}

func TestOperatorWorker(t *testing.T) {
	if os.Getenv("FQ_OPERATOR_CHILD") != "1" {
		return
	}
	for i, v := range os.Args {
		if v == "--" {
			Run(os.Args[i+1:])
			os.Exit(0)
		}
	}
	t.Fatal("missing operator command")
}

func TestStdioWorker(t *testing.T) {
	if os.Getenv("FQ_CHILD") == "1" {
		os.Exit(client.CLI([]string{"mcp"}))
	}
}

func TestRecords(t *testing.T) {
	url := os.Getenv("FQ_TEST_DATABASE")
	if url == "" {
		t.Skip("set FQ_TEST_DATABASE to a disposable Postgres database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	check(err)
	defer admin.Close()
	exec := func(sql string, args ...any) { _, err := admin.Exec(ctx, sql, args...); check(err) }
	exec(postgres.Schema)
	exec("do $$ begin if not exists(select from pg_roles where rolname='fq_runtime') then create role fq_runtime;end if;end $$")
	exec(postgres.Grants)
	var since string
	check(admin.QueryRow(ctx, "select clock_timestamp()::text").Scan(&since))
	cfg, err := pgxpool.ParseConfig(url)
	check(err)
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error { _, e := c.Exec(ctx, "set role fq_runtime"); return e }
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	check(err)
	defer pool.Close()
	s := newService(pool)
	a, b, id := uid(), uid(), uid()
	exec("insert into tenants(id) values($1),($2)", a, b)
	issue := func(tenant, domain, role string) string {
		token := uid()
		exec("insert into identities values($1,$2,$3,$4,$5,now()+interval '1 day',false)", hash(token), tenant, uid(), domain, role)
		return token
	}
	x, y, other, otherDomain := issue(a, "d", "sales"), issue(a, "d", "sales"), issue(b, "d", "sales"), issue(a, "alt", "sales")
	exec("insert into objects(tenant,domain,id,collection,data) values($1,'d',$2,'candidates','{\"title\":\"sample\",\"amount\":12345}')", a, id)
	call := func(token, method, path, key, input string, want ...int) M {
		r := httptest.NewRequest(method, "/v1/"+path, strings.NewReader(input))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out M
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Error(err)
		}
		if strings.Contains(w.Body.String(), `"amount":12345`) {
			t.Error("amount leaked")
		}
		for _, v := range want {
			if v == w.Code {
				return out
			}
		}
		t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		return out
	}
	t.Run("two reviewers and corrected evidence", func(t *testing.T) {
		tenant := uid()
		exec("insert into tenants(id) values($1)", tenant)
		analyst, manager, second, engineer, sales := issue(tenant, "d", "analyst"), issue(tenant, "d", "manager"), issue(tenant, "d", "manager"), issue(tenant, "d", "engineer"), issue(tenant, "d", "sales")
		ownerID := call(sales, "GET", "context", "", "", 200).Str("actor")
		add := func(replaces string) (string, string) {
			call(analyst, "POST", "observations", uid(), `{"source_version_id":"E1","excerpt":"drawing list"}`, 202)
			var oid string
			check(admin.QueryRow(ctx, "select id from objects where tenant=$1 and state='pending_review' and collection='observations'", tenant).Scan(&oid))
			body := `{"revision":1,"issuer":"A","notice":"17","lot":"A","phase":"I","title":"demo","replaces":"` + replaces + `"}`
			call(analyst, "POST", "observations/"+oid+"/reviews", uid(), body, 403)
			got := call(engineer, "POST", "observations/"+oid+"/reviews", uid(), body, 200)
			return oid, got.Str("candidate_id")
		}
		first, candidate := add("")
		_, dup := add("")
		if dup != candidate {
			t.Fatal("duplicate candidate")
		}
		propose := func(rev string) string {
			body := `{"kind":"candidate.convert","target":{"id":"` + candidate + `","revision":` + rev + `},"values":{"title":"test","owner_id":"` + ownerID + `","next_action":"call","next_action_at":"2027-01-12T00:00:00Z"}}`
			call(analyst, "POST", "proposals/preview", "", body, 200)
			return call(analyst, "POST", "proposals", uid(), body, 202).Str("proposal_id")
		}
		old := propose("1")
		add(first)
		decision := `{"proposal_revision":1,"decision":"approved"}`
		confirm := func(tok, path string) string {
			result := call(tok, "POST", strings.TrimSuffix(path, "decisions")+"confirmations", uid(), decision, 200)
			return strings.TrimSuffix(decision, "}") + ",\"confirmation\":\"" + result.Str("confirmation") + "\"}"
		}
		stale := call(manager, "POST", "proposals/"+old+"/decisions", uid(), confirm(manager, "proposals/"+old+"/decisions"), 409)
		if stale.Str("code") != "STALE_EVIDENCE" {
			t.Error(stale)
		}
		path := "proposals/" + propose("2") + "/decisions"
		call(analyst, "POST", path, uid(), decision, 403)
		var wg sync.WaitGroup
		for _, tok := range []string{manager, second} {
			wg.Add(1)
			go func() { defer wg.Done(); call(tok, "POST", path, uid(), confirm(tok, path), 200, 409) }()
		}
		wg.Wait()
		var n int
		check(admin.QueryRow(ctx, "select count(*) from objects where tenant=$1 and collection='opportunities'", tenant).Scan(&n))
		if n != 1 {
			t.Fatalf("opportunities: %d", n)
		}
	})
	t.Run("cli and mcp", func(t *testing.T) {
		ts := httptest.NewServer(s)
		defer ts.Close()
		token := issue(b, "bridge", "analyst")
		t.Setenv("FQ_TOKEN", token)
		t.Setenv("FQ_URL", ts.URL)
		if client.CLI([]string{"whoami", "--json"}) != 0 || client.CLI([]string{"records", "find", "candidates", "--limit", "5", "--json"}) != 0 {
			t.Fatal("cli")
		}
		c := client.New(ts.URL, token, nil)
		t.Run("streamable", func(t *testing.T) {
			transport := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: authTransport(token)}}
			session, e := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "0.1"}, nil).Connect(ctx, transport, nil)
			check(e)
			defer session.Close()
			result, e := session.CallTool(ctx, &mcp.CallToolParams{Name: "fq_context", Arguments: M{}})
			check(e)
			if result.IsError {
				t.Fatal("context failed")
			}
		})
		t.Run("stdio", func(t *testing.T) {
			path, err := os.Executable()
			check(err)
			cmd := process.Command(path, "-test.run=^TestStdioWorker$")
			cmd.Env = []string{"FQ_CHILD=1", "FQ_URL=" + ts.URL, "FQ_TOKEN=" + token, "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
			con, e := mcp.NewClient(&mcp.Implementation{Name: "stdio-test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
			check(e)
			defer con.Close()
			result, e := con.CallTool(ctx, &mcp.CallToolParams{Name: "fq_context", Arguments: M{}})
			check(e)
			if result.IsError {
				t.Fatal("stdio failed")
			}
		})
		server := c.Bridge(ctx)
		left, right := mcp.NewInMemoryTransports()
		ss, e := server.Connect(ctx, left, nil)
		check(e)
		defer ss.Close()
		cs, e := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.1"}, nil).Connect(ctx, right, nil)
		check(e)
		defer cs.Close()
		tools, e := cs.ListTools(ctx, nil)
		check(e)
		if len(tools.Tools) != 17 {
			t.Fatal(len(tools.Tools))
		}
		for _, tool := range tools.Tools {
			if strings.Contains(tool.Name, "decision") {
				t.Fatal("approval exposed")
			}
		}
		res, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: "fq_search", Arguments: M{"body": M{"collection": "candidates"}}})
		check(e)
		if res.IsError {
			t.Fatal(res.Content)
		}
		res, e = cs.CallTool(ctx, &mcp.CallToolParams{Name: "fq_propose", Arguments: M{"idempotency_key": "proposal", "body": M{"kind": "hypothesis.create", "values": M{"title": "market"}, "inference": "needs validation"}}})
		check(e)
		if res.IsError {
			t.Fatal(res.Content)
		}
		called := map[string]bool{"fq_search": true, "fq_propose": true}
		invoke := func(name string, args M) M {
			res, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if e != nil {
				t.Fatal(name, e)
			}
			if res.IsError {
				t.Fatalf("%s: %s", name, res.Content[0].(*mcp.TextContent).Text)
			}
			var out M
			check(json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out))
			called[name] = true
			return out
		}
		mgr := issue(b, "bridge", "manager")
		call(mgr, "POST", "watches", "watch", `{"watch_id":"W","collector":"bot"}`, 200)
		for _, name := range []string{"fq_health", "fq_digest", "fq_watch"} {
			invoke(name, M{"id": "W"})
		}
		invoke("fq_context", M{})

		invoke("fq_collections", M{})
		invoke("fq_describe", M{"id": "candidates"})
		invoke("fq_queue", M{"id": "mine"})
		obs := invoke("fq_observe", M{"idempotency_key": "e1", "body": M{"source_version_id": "e1", "excerpt": "project"}})
		invoke("fq_receipt", M{"id": obs.Str("receipt_id")})
		var oid, pid string
		check(admin.QueryRow(ctx, "select id from objects where tenant=$1 and domain='bridge' and collection='observations'", b).Scan(&oid))
		check(admin.QueryRow(ctx, "select id from objects where tenant=$1 and domain='bridge' and collection='proposals'", b).Scan(&pid))
		invoke("fq_get", M{"id": oid})
		invoke("fq_related", M{"id": oid})
		invoke("fq_evidence", M{"id": oid})
		invoke("fq_proposal", M{"id": pid})
		body := M{"kind": "hypothesis.create", "values": M{"title": "market"}, "inference": "needs validation"}
		invoke("fq_preview", M{"body": body})
		replay, status := c.Invoke(ctx, client.ByTool("fq_propose"), "", "proposal", body)
		if status != 202 || replay.Str("proposal_id") != pid {
			t.Fatalf("cross adapter retry: %v", replay)
		}
		testDealScenario(t, invoke, call, issue, b, mgr, token, other)
		for _, tool := range tools.Tools {
			if !called[tool.Name] {
				t.Errorf("unexercised: %s", tool.Name)
			}
		}
		for _, args := range []string{"collections list", "schema show candidates", "records get " + oid, "records related " + oid, "records find observations --fields id,title --eq state=pending_review --limit 3", "queues list mine", "claims evidence " + oid, "watches get W", "watches digest W", "watches health W", "proposals get " + pid, "receipts get " + obs.Str("receipt_id")} {
			if client.CLI(strings.Fields(args)) != 0 {
				t.Errorf("cli %s", args)
			}
		}
		if client.CLI([]string{"records", "find", "candidates", "--limit", "1000"}) != 2 {
			t.Error("CLI invalid limit")
		}
		if client.CLI([]string{"records", "get", "unknown"}) != 4 {
			t.Error("CLI not found")
		}
	})
	t.Run("lease fencing and extraction", func(t *testing.T) {
		mgr, worker, extractor, agent := issue(b, "jobs", "manager"), issue(b, "jobs", "collector"), issue(b, "jobs", "extractor"), issue(b, "jobs", "analyst")
		post := func(token, path string, v M, status int) M {
			raw, _ := json.Marshal(v)
			return call(token, "POST", path, uid(), string(raw), status)
		}
		actor := call(worker, "GET", "context", "", "", 200).Str("actor")
		watch := M{"watch_id": "W1"}
		post(mgr, "watches", M{"watch_id": "W1", "collector": actor}, 200)
		post(agent, "leases", watch, 403)
		l := post(worker, "leases", watch, 200)
		l["watch_id"] = "W1"
		post(worker, "leases/"+l.Str("lease_id")+"/renew", l, 200)
		exec("update watches set expires=now() where tenant=$1", b)
		next := post(worker, "leases", watch, 200)
		post(worker, "ingest-batches", l, 409)
		next["watch_id"] = "W1"
		next["next"] = "p1"
		next["parsed"] = true
		next["items"] = []M{{"external_id": "P17", "excerpt": "requirements", "version": 1}}
		result := post(worker, "ingest-batches", next, 200)
		if integer(result["added"]) != 1 {
			t.Fatal("not captured")
		}
		next["from"] = "p1"
		next["next"] = "p2"
		next["checkpoint_version"] = 1
		result = post(worker, "ingest-batches", next, 200)
		if integer(result["added"]) != 0 {
			t.Fatal("duplicate")
		}
		task := post(extractor, "extractions/claim", watch, 200)
		id := task.Str("extraction_id")
		post(extractor, "extractions/"+id+"/renew", task, 200)
		task["status"] = "done"
		result = post(extractor, "extractions/"+id+"/results", task, 200)
		post(extractor, "extractions/"+id+"/results", task, 409)
		if post(extractor, "extractions/claim", watch, 200).Str("status") != "empty" {
			t.Fatal("queue not empty")
		}
		o := result.Str("observation_id")
		review := post(mgr, "observations/"+o+"/reviews", M{"issuer": "I", "lot": "A", "phase": "1", "notice": "P17", "revision": 1, "title": "drawing"}, 200)
		proposal := post(agent, "proposals", M{"kind": "candidate.reject", "target": M{"id": review.Str("candidate_id"), "revision": 1}, "values": M{"title": "bad fit", "reason": "none"}}, 202)
		next["from"] = "p2"
		next["next"] = "p3"
		next["checkpoint_version"] = 2
		next["items"] = []M{{"external_id": "P17", "excerpt": "correction", "version": 2}}
		post(worker, "ingest-batches", next, 200)
		path := "proposals/" + proposal.Str("proposal_id")
		decision := M{"decision": "approved", "proposal_revision": 1}
		challenge := post(mgr, path+"/confirmations", decision, 200)
		decision["confirmation"] = challenge.Str("confirmation")
		if post(mgr, path+"/decisions", decision, 409).Str("code") != "STALE_EVIDENCE" {
			t.Error("old proposal approved before extraction")
		}
		for _, suffix := range []string{"", "/health", "/digest"} {
			call(agent, "GET", "watches/W1"+suffix, "", "", 200)
		}
	})
	t.Run("snapshot replay and ack", func(t *testing.T) {
		token := issue(b, "sync", "consumer")
		producer := issue(b, "sync", "analyst")
		add := func() {
			call(producer, "POST", "observations", uid(), `{"source_version_id":"e","excerpt":"sample"}`, 202)
		}
		add()
		snap := call(token, "POST", "snapshots", uid(), `{"collection":"observations"}`, 200)
		sub := snap.Str("snapshot_id")
		add()
		page := call(token, "GET", "snapshots/"+sub+"/pages", "", "", 200)
		if len(page["items"].([]any)) != 1 {
			t.Error("snapshot drift")
		}
		pull := func() M { return call(token, "GET", "changes?subscription="+sub, "", "", 200) }
		events := pull()
		if len(events["events"].([]any)) != 1 || pull().Str("page_receipt") != events.Str("page_receipt") {
			t.Fatal("bad event replay")
		}
		ack := "subscriptions/" + sub + "/acks"
		call(token, "POST", ack, uid(), `{"page_receipt":"x"}`, 409)
		for i := 0; i < 2; i++ {
			call(token, "POST", ack, uid(), `{"page_receipt":"`+events.Str("page_receipt")+`"}`, 200)
		}
		if len(pull()["events"].([]any)) != 0 {
			t.Fatal("ack not persisted")
		}
		call(token, "POST", "actions/test/receipts", uid(), `{"external_id":"task1"}`, 200)
		call(token, "POST", "actions/test/receipts", uid(), `{"external_id":"task2"}`, 409)
		call(token, "GET", "actions/test", "", "", 200)
	})
	t.Run("browser", func(t *testing.T) {
		ts := httptest.NewServer(s)
		defer ts.Close()
		user := issue(b, "browser", "analyst")
		mgr := issue(b, "browser", "manager")
		call(user, "POST", "proposals", uid(), `{"kind":"hypothesis.create","values":{"title":"<script>invalid()</script>"},"inference":"human check"}`, 202)
		testBrowser(t, ts.URL, mgr, user, issue(b, "browser", "sales"))
	})
	t.Run("jobs", func(t *testing.T) {
		mgr := issue(b, "files", "manager")
		post := func(path, data string) M { return call(mgr, "POST", "jobs"+path, uid(), data, 200) }
		id := post("", `{"kind":"import","collection":"observations"}`).Str("job_id")
		post("/"+id+"/chunks", `{"part":0,"items":[{"source_version_id":"e","excerpt":"title"},{"source_version_id":"e","excerpt":"title"}]}`)
		if integer(post("/"+id+"/preview", "")["duplicates"]) != 1 {
			t.Fatal("duplicates")
		}
		if integer(post("/"+id+"/apply", "")["added"]) != 1 {
			t.Fatal("import")
		}
		exp := post("", `{"kind":"export","collection":"observations"}`).Str("job_id")
		post("/"+exp+"/advance", "")
		call(mgr, "GET", "jobs/"+exp, "", "", 200)
		file := call(mgr, "GET", "jobs/"+exp+"/chunks?part=0", "", "", 200)
		if len(file["items"].([]any)) != 1 {
			t.Error("export")
		}
		c := post("", `{"kind":"export","collection":"observations"}`).Str("job_id")
		post("/"+c+"/cancel", "")
		call(mgr, "GET", "jobs/"+c+"/chunks?part=0", "", "", 422)
	})
	t.Run("admin", func(t *testing.T) {
		ts := httptest.NewServer(s)
		defer ts.Close()
		admin := client.New(ts.URL, issue(b, "admin", "admin"), nil)
		auditor := client.New(ts.URL, issue(b, "admin", "auditor"), nil)
		key := uid()
		u := client.New(ts.URL, key, nil)
		for _, v := range []struct {
			c    client.Client
			e    client.Endpoint
			body M
			want int
		}{
			{admin, client.Command("admin add"), M{"actor": "user", "role": "sales", "ttl_minutes": 30, "digest": hex.EncodeToString(hash(key))}, 200},
			{u, client.ByTool("fq_context"), nil, 200},
			{u, client.Command("admin revoke"), M{"actor": "user"}, 403},
			{admin, client.Command("admin revoke"), M{"actor": "user"}, 200},
			{u, client.ByTool("fq_context"), nil, 401},
			{auditor, client.Command("admin audit"), nil, 200},
		} {
			result, status := v.c.Invoke(ctx, v.e, "", uid(), v.body)
			if status != v.want {
				t.Error(status, result)
			}
		}
	})
	t.Run("denied audit", func(t *testing.T) {
		viewer := issue(b, "rejected", "analyst")
		call(viewer, "POST", "records/test/activities", uid(), `{"note":"x"}`, 403)
		var count int
		check(admin.QueryRow(ctx, "select count(*) from audit where tenant=$1 and domain='rejected' and status=403", b).Scan(&count))
		if count != 1 {
			t.Errorf("expected a single denied operation, got %d", count)
		}
	})
	t.Run("pagination and scoped actions", func(t *testing.T) {
		manager := issue(b, "pages", "manager")
		sales := issue(b, "pages", "sales")
		exec("insert into objects(tenant,domain,id,collection,data) select $1,'pages',i::text,'candidates','{}'::jsonb from generate_series(1,24)i", b)
		find := func(tok string, limit int, cursor string, n int) M {
			raw, e := json.Marshal(M{"collection": "candidates", "limit": limit, "cursor": cursor})
			check(e)
			return call(tok, "POST", "records/search", "", string(raw), n)
		}
		first := find(manager, 20, "", 200)
		cursor := first.Str("next_cursor")
		if cursor == "" || len(first["items"].([]any)) != 20 {
			t.Fatal("first page")
		}
		if len(find(manager, 20, cursor, 200)["items"].([]any)) != 4 {
			t.Fatal("page two")
		}
		find(sales, 20, cursor, 410)
		find(manager, 10, cursor, 410)
		call(sales, "POST", "records/search", "", `{"collection":"opportunities","fields":["amount"]}`, 403)
		call(sales, "POST", "records/search", "", `{"collection":"opportunities","eq":{"amount":"12"}}`, 403)
		agg := `{"collection":"candidates","group_by":"state"}`
		call(manager, "POST", "records/aggregate", "", agg, 200)
		call(sales, "POST", "records/aggregate", "", agg, 403)
		call(manager, "POST", "records/aggregate", "", `{"collection":"candidates","group_by":"amount"}`, 403)
		actorID := call(sales, "GET", "context", "", "", 200).Str("actor")
		call(manager, "POST", "records/1/transfers", uid(), `{"owner":"`+actorID+`","revision":1}`, 200)
		for _, queue := range []string{"unassigned", "mine", "review", "handover", "overdue", "needs_evidence"} {
			call(manager, "GET", "queues/"+queue, "", "", 200)
		}
		call(sales, "GET", "queues/handover", "", "", 403)
		call(sales, "POST", "records/search", "", strings.Repeat("a", 262145), 413)
		exec("update tenants set policy=policy+1 where id=$1", b)
		find(manager, 20, cursor, 410)
	})
	t.Run("sales lifecycle", func(t *testing.T) {
		rep := issue(b, "sales", "sales")
		mgr := issue(b, "sales", "manager")
		submit := func(actor, path string, body M, status int) M {
			raw, e := json.Marshal(body)
			check(e)
			return call(actor, "POST", path, uid(), string(raw), status)
		}
		approve := func(kind, id string, rev int, v M) string {
			body := M{"kind": kind, "values": v}
			if id != "" {
				body["target"] = M{"id": id, "revision": rev}
			}
			prop := submit(rep, "proposals", body, 202).Str("proposal_id")
			for _, endpoint := range []string{"records/", "proposals/"} {
				output, _ := json.Marshal(call(rep, "GET", endpoint+prop, "", "", 200))
				if strings.Contains(string(output), "private-address") || strings.Contains(string(output), "120.50") {
					t.Fatal("leak in " + endpoint)
				}
			}
			decision := M{"decision": "approved", "proposal_revision": 1}
			path := "proposals/" + prop
			decision["confirmation"] = submit(mgr, path+"/confirmations", decision, 200).Str("confirmation")
			return submit(mgr, path+"/decisions", decision, 200).Str("result")
		}
		company := approve("company.create", "", 0, M{"title": "Test", "registration": "r1", "jurisdiction": "CN"})
		contact := approve("contact.create", company, 1, M{"title": "Buyer", "contact_detail": "private-address"})
		body, _ := json.Marshal(call(rep, "GET", "records/"+contact, "", "", 200))
		if strings.Contains(string(body), "private-address") {
			t.Error("contact leaked")
		}
		opportunity := uid()
		exec("insert into objects(tenant,domain,id,collection,data) values($1,'sales',$2,'opportunities','{}')", b, opportunity)
		approve("opportunity.link", opportunity, 1, M{"title": "Bind", "company_id": company})
		if object(call(rep, "GET", "opportunities/"+opportunity+"/brief", "", "", 200)["company"]).Str("id") != company {
			t.Fatal("failed to bind legacy opportunity")
		}
		approve("opportunity.advance", opportunity, 2, M{"title": "Contract", "stage": "won", "amount": "120.50", "currency": "CNY", "reason": "signed"})
		payment := approve("payment.record", opportunity, 3, M{"title": "receipt", "payment_ref": "P-1", "amount": "120.50", "currency": "CNY", "paid_on": "2026-03-01"})
		body, _ = json.Marshal(call(rep, "GET", "records/"+payment, "", "", 200))
		if strings.Contains(string(body), "120.50") {
			t.Error("amount leaked")
		}
		body, _ = json.Marshal(call(mgr, "GET", "records/"+payment, "", "", 200))
		if !strings.Contains(string(body), "120.50") {
			t.Error("amount missing")
		}
		submit(rep, "jobs", M{"collection": "payments", "kind": "export"}, 403)
		consumer := issue(b, "sales", "consumer")
		for _, name := range []string{"proposals", "payments", "contacts"} {
			snapshot := submit(consumer, "snapshots", M{"collection": name}, 200).Str("snapshot_id")
			payload, _ := json.Marshal(call(consumer, "GET", "snapshots/"+snapshot+"/pages", "", "", 200))
			if strings.Contains(string(payload), "private-address") || strings.Contains(string(payload), "120.50") {
				t.Error("leak in " + name)
			}
		}

	})
	t.Run("feed", func(t *testing.T) {
		py, err := process.LookPath("python")
		if err != nil {
			t.Skip("Python 3 not installed")
		}
		ts := httptest.NewServer(s)
		defer ts.Close()
		feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("credentials forwarded")
			}
			cursor := r.URL.Query().Get("cursor")
			next := "a"
			if cursor == "a" {
				next = "b"
			} else if cursor != "" {
				t.Error("bad cursor")
			}
			send(w, 200, M{"next": next, "complete": true, "items": []M{{"external_id": "P17", "version": 1, "excerpt": "example"}}})
		}))
		defer feed.Close()
		mgr, collector, extractor := issue(b, "feed", "manager"), issue(b, "feed", "collector"), issue(b, "feed", "extractor")
		actor := call(collector, "GET", "context", "", "", 200).Str("actor")
		call(mgr, "POST", "watches", uid(), "{\"watch_id\":\"W\",\"collector\":\""+actor+"\"}", 200)
		run := func(action, name string) M {
			cmd := process.Command(py, "../../examples/feed.py", action, "W", name)
			cmd.Env = []string{"FQ_URL=" + ts.URL, "FQ_SOURCE=" + feed.URL, "FQ_COLLECTOR=" + collector, "FQ_EXTRACTOR=" + extractor, "SystemRoot=" + os.Getenv("SystemRoot"), "PATH=" + os.Getenv("PATH")}
			out, e := cmd.CombinedOutput()
			if e != nil {
				t.Fatalf("%v %s", e, out)
			}
			var result M
			check(json.Unmarshal(out, &result))
			return result
		}
		first := run("collect", "1")
		if run("collect", "1").Str("batch_id") != first.Str("batch_id") {
			t.Fatal("replayed batch")
		}
		exec("update watches set expires=now() where tenant=$1 and domain='feed'", b)
		if integer(run("collect", "2")["added"]) != 0 {
			t.Fatal("unexpected duplicate")
		}
		if run("extract", "1").Str("status") != "done" || run("extract", "2").Str("status") != "empty" {
			t.Error("unprocessed work")
		}
	})
	t.Run("template identity and feedback", func(t *testing.T) {
		rep := issue(b, "template", "analyst")
		mgr := issue(b, "template", "manager")
		request := func(tok, path string, body M, status int) M {
			raw, _ := json.Marshal(body)
			return call(tok, "POST", path, uid(), string(raw), status)
		}
		create := func(line, decision string, status int) {
			body := M{"kind": "exception.create", "values": M{"supplier": "S", "order_no": "A", "line": line, "delivery": "1", "title": "late"}, "inference": "deadline"}
			id := request(rep, "proposals", body, 202).Str("proposal_id")
			path := "proposals/" + id
			confirm := M{"decision": decision, "proposal_revision": 1}
			confirm["confirmation"] = request(mgr, path+"/confirmations", confirm, 200).Str("confirmation")
			request(mgr, path+"/decisions", confirm, status)
		}
		create("L1", "approved", 200)
		create("L1", "approved", 409)
		create("L2", "approved", 200)
		create("L3", "needs_evidence", 200)
		create("L4", "rejected", 200)
		results := request(rep, "records/search", M{"collection": "exceptions"}, 200)
		if len(results["items"].([]any)) != 2 {
			t.Fatal("unexpected deliveries")
		}
		request(rep, "proposals", M{"kind": "exception.create", "values": M{"title": "missing batch"}, "inference": "late"}, 422)
	})
	operatorRun := func(ok bool, args ...string) string {
		t.Helper()
		cmd := process.Command(os.Args[0], append([]string{"-test.run=^TestOperatorWorker$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "DATABASE_URL="+url, "FQ_OPERATOR_CHILD=1")
		out, err := cmd.Output()
		if (err == nil) != ok {
			t.Fatalf("operator %s expected success=%t, got %v", args[0], ok, err)
		}
		return strings.TrimSpace(string(out))
	}
	t.Run("operator", func(t *testing.T) {
		tenant := uid()
		operatorRun(true, "migrate")
		operatorRun(true, "init", tenant, "external")
		before := operatorRun(true, "issue", tenant, "team", "test", "manager")
		if call(before, "GET", "context", "", "", 200)["external_crm"] != true {
			t.Fatal("external mode lost")
		}
		after := operatorRun(true, "rotate", tenant, "team", "test", "manager")
		call(before, "GET", "context", "", "", 401)
		call(after, "GET", "context", "", "", 200)
	})
	t.Run("agent delegation", func(t *testing.T) {
		ts := httptest.NewServer(s)
		defer ts.Close()
		operator := client.New(ts.URL, issue(b, "delegates", "admin"), nil)
		mgr := issue(b, "delegates", "manager")
		supervisor := call(mgr, "GET", "context", "", "", 200).Str("actor")
		delegated := uid()
		data := M{"ttl_minutes": 20, "sponsor": supervisor, "actor": "helper", "purpose": "proposal", "role": "analyst", "digest": hex.EncodeToString(hash(delegated))}
		result, status := operator.Invoke(ctx, client.Command("admin add"), "", uid(), data)
		if status != 200 {
			t.Fatal(status, result)
		}
		operatorRun(false, "rotate", b, "delegates", "helper", "analyst")
		if call(delegated, "GET", "context", "", "", 200).Str("sponsor") != supervisor {
			t.Fatal("missing sponsor")
		}
		proposal := call(delegated, "POST", "proposals", uid(), `{"kind":"hypothesis.create","values":{"title":"Work"},"inference":"possible"}`, 202)
		call(mgr, "POST", "proposals/"+proposal.Str("proposal_id")+"/decisions", uid(), `{"decision":"approved","proposal_revision":1}`, 403)
		_, status = operator.Invoke(ctx, client.Command("admin revoke"), "", uid(), M{"actor": supervisor})
		if status != 200 {
			t.Fatal(status)
		}
		call(delegated, "GET", "context", "", "", 401)
	})
	t.Run("personal and external CRM", func(t *testing.T) {
		personal, external := uid(), uid()
		exec("insert into tenants(id,personal,external_crm) values($1,true,false),($2,false,true)", personal, external)
		me := issue(personal, "private", "manager")
		proposal := call(me, "POST", "proposals", uid(), `{"kind":"hypothesis.create","values":{"title":"Research"},"inference":"Need evidence"}`, 202)
		if len(call(me, "GET", "queues/review", "", "", 200)["items"].([]any)) != 1 {
			t.Fatal("personal queue")
		}
		path := "proposals/" + proposal.Str("proposal_id")
		decision := `{"decision":"approved","proposal_revision":1}`
		code := call(me, "POST", path+"/confirmations", uid(), decision, 200).Str("confirmation")
		call(me, "POST", path+"/decisions", uid(), strings.TrimSuffix(decision, "}")+",\"confirmation\":\""+code+"\"}", 200)
		agent := issue(external, "company", "analyst")
		for kind := range dealCommands {
			call(agent, "POST", "proposals", uid(), `{"kind":"`+kind+`"}`, 403)
		}
		call(agent, "POST", "proposals", uid(), `{"kind":"candidate.convert"}`, 403)
		exec("insert into objects(tenant,domain,id,collection,data) values($1,'company','C','candidates','{\"observation\":\"O\"}')", external)
		call(agent, "POST", "proposals", uid(), `{"kind":"candidate.suggest","target":{"id":"C","revision":1},"values":{"title":"External check"}}`, 202)
	})
	path := "records/" + id
	call("bad", "GET", "context", "", "", 401)
	call(x, "GET", path, "", "", 200)
	for _, tok := range []string{other, otherDomain} {
		call(tok, "GET", path, "", "", 404)
	}
	claim := path + "/assignments"
	var wg sync.WaitGroup
	for _, tok := range []string{x, y} {
		wg.Add(1)
		go func() { defer wg.Done(); call(tok, "POST", claim, "same", `{"revision":1}`, 200, 409) }()
	}
	wg.Wait()
	var owner string
	var rev int
	check(admin.QueryRow(ctx, "select owner,revision from objects where tenant=$1 and id=$2", a, id).Scan(&owner, &rev))
	if rev != 2 || owner == "" {
		t.Fatal("expected one winner")
	}
	if call(x, "GET", "context", "", "", 200).Str("actor") != owner {
		x, y = y, x
	}
	got := call(x, "POST", claim, "same", `{"revision":1}`, 200)
	call(x, "POST", claim, "same", `{"revision":2}`, 409)
	call(x, "GET", "receipts/"+got.Str("receipt_id"), "", "", 200)
	call(y, "GET", "receipts/"+got.Str("receipt_id"), "", "", 404)
	call(y, "PATCH", path, "edit", `{"revision":2,"title":"changed"}`, 403)
	call(x, "PATCH", path, "edit", `{"revision":2,"title":"changed"}`, 200)
	call(x, "POST", path+"/activities", "add", `{"note":"contacted"}`, 200)
	call(y, "POST", path+"/activities", "add", `{"note":"checked"}`, 200)
	call(x, "POST", "records/search", "", `{"collection":"candidates"}`, 200)
	var n int
	check(admin.QueryRow(ctx, "select count(*) from events where tenant=$1", a).Scan(&n))
	if n != 4 {
		t.Fatalf("events %d", n)
	}
	exec("update identities set revoked=true where digest=$1", hash(x))
	call(x, "POST", claim, "same", `{"revision":1}`, 401)
	if os.Getenv("FQ_CHECK_ROUTES") == "1" {
		var ops []string
		check(admin.QueryRow(ctx, "select array(select distinct op from audit where status between 200 and 299 and created >= $1::text::timestamptz)", since).Scan(&ops))
		verifyAuditRoutes(t, ops)
	}
}
