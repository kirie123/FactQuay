package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type endpoint struct{ cli, tool, method, path, description string }

var endpoints = []endpoint{
	{"admin add", "", "POST", "admin/v1/members", ""},
	{"admin revoke", "", "POST", "admin/v1/revoke", ""},
	{"admin audit", "", "GET", "admin/v1/audit", ""},
	{"jobs create", "", "POST", "jobs", ""},
	{"jobs get", "", "GET", "jobs/{id}", ""},
	{"jobs cancel", "", "POST", "jobs/{id}/cancel", ""},
	{"jobs advance", "", "POST", "jobs/{id}/advance", ""},
	{"jobs upload", "", "POST", "jobs/{id}/chunks", ""},
	{"jobs download", "", "GET", "jobs/{id}/chunks", ""},
	{"import preview", "", "POST", "jobs/{id}/preview", ""},
	{"import apply", "", "POST", "jobs/{id}/apply", ""},
	{"export", "", "POST", "jobs", ""},
	{"snapshots open", "", "POST", "snapshots", ""},
	{"snapshots read", "", "GET", "snapshots/{id}/pages", ""},
	{"changes pull", "", "GET", "changes", ""},
	{"changes ack", "", "POST", "subscriptions/{id}/acks", ""},
	{"actions get", "", "GET", "actions/{id}", ""},
	{"actions report", "", "POST", "actions/{id}/receipts", ""},
	{"watches get", "fq_watch", "GET", "watches/{id}", "Read approved source state"},
	{"watches health", "fq_health", "GET", "watches/{id}/health", "Read backlog and coverage"},
	{"watches digest", "fq_digest", "GET", "watches/{id}/digest", "List recent observations"},
	{"watches create", "", "POST", "watches", ""},
	{"scans claim", "", "POST", "leases", ""},
	{"scans renew", "", "POST", "leases/{id}/renew", ""},
	{"scans batch", "", "POST", "ingest-batches", ""},
	{"extracts claim", "", "POST", "extractions/claim", ""},
	{"extracts renew", "", "POST", "extractions/{id}/renew", ""},
	{"extracts finish", "", "POST", "extractions/{id}/results", ""},
	{"whoami", "fq_context", "GET", "context", "Show current tenant and effective role"},
	{"collections list", "fq_collections", "GET", "collections", "List supported collections"},
	{"schema show", "fq_describe", "GET", "collections/{id}/schema", "Show collection fields"},
	{"records aggregate", "fq_aggregate", "POST", "records/aggregate", "Grouped counts by state for managers, minimum group size 3"},
	{"records find", "fq_search", "POST", "records/search", "Search body: collection, eq, fields, limit and cursor"},
	{"records get", "fq_get", "GET", "records/{id}", "Get current record by id"},
	{"records related", "fq_related", "GET", "records/{id}/edges", "List related records"},
	{"claims evidence", "fq_evidence", "GET", "claims/{id}/evidence", "Read untrusted evidence by observation id"},
	{"queues list", "fq_queue", "GET", "queues/{id}", "Queue id: mine, unassigned, review, overdue, needs_evidence, handover"},
	{"observations add", "fq_observe", "POST", "observations", "Submit unverified source_version_id, locator and excerpt"},
	{"proposals preview", "fq_preview", "POST", "proposals/preview", "Preview a proposed change without writing"},
	{"proposals create", "fq_propose", "POST", "proposals", "Submit kind, target, values and inference for human review"},
	{"proposals get", "fq_proposal", "GET", "proposals/{id}", "Read pending or decided proposal"},
	{"receipts get", "fq_receipt", "GET", "receipts/{id}", "Read your own receipt"},
	{"records claim", "", "POST", "records/{id}/assignments", ""},
	{"records edit", "", "PATCH", "records/{id}", ""},
	{"records transfer", "", "POST", "records/{id}/transfers", ""},
	{"activities add", "", "POST", "records/{id}/activities", ""},
	{"observations review", "", "POST", "observations/{id}/reviews", ""},
}

func (e endpoint) writes() bool {
	return e.method != "GET" && e.tool != "fq_aggregate" && e.tool != "fq_search" && e.tool != "fq_preview"
}

var safeID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

type client struct {
	base, token string
	transport   http.RoundTripper
}

func (c client) invoke(ctx context.Context, e endpoint, id, key string, in M) (M, int) {
	invalid := M{"code": "INVALID_INPUT"}
	if strings.Contains(e.path, "{id}") && !safeID.MatchString(id) || e.writes() && key == "" {
		return invalid, 422
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return invalid, 400
	}
	if e.method == "GET" {
		raw = nil
	}
	addr := strings.TrimRight(c.base, "/") + "/v1/" + strings.ReplaceAll(e.path, "{id}", id)
	if strings.HasPrefix(e.path, "admin/") {
		addr = strings.TrimRight(c.base, "/") + "/" + e.path
	}
	req, err := http.NewRequestWithContext(ctx, e.method, addr, bytes.NewReader(raw))
	if err != nil {
		return invalid, 400
	}
	if e.method == "GET" {
		params := req.URL.Query()
		for _, key := range []string{"cursor", "subscription", "part"} {
			if in.str(key) != "" {
				params.Set(key, in.str(key))
			}
		}
		req.URL.RawQuery = params.Encode()
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	h := http.Client{Transport: c.transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := h.Do(req)
	if err != nil {
		return M{"code": "UNKNOWN_OUTCOME"}, 503
	}
	defer resp.Body.Close()
	var out M
	if json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&out) != nil {
		return M{"code": "INVALID_RESPONSE"}, 503
	}
	return out, resp.StatusCode
}
func (c client) bridge(ctx context.Context) *mcp.Server {

	who, _ := c.invoke(ctx, byTool("fq_context"), "", "", nil)
	return c.tools(who)
}
func (c client) tools(who M) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "factquay", Version: "0.1.0"}, nil)
	for _, e := range endpoints {
		if e.tool == "" || e.tool == "fq_aggregate" && who.str("role") != "manager" {
			continue
		}
		if e.writes() && who.str("role") != "analyst" {
			continue
		}
		props := M{}
		required := []string{}
		if strings.Contains(e.path, "{id}") {
			props["id"] = M{"type": "string"}
			required = append(required, "id")
		}
		if e.method == "POST" {
			props["body"] = M{"type": "object"}
			required = append(required, "body")
		}
		if e.writes() {
			props["idempotency_key"] = M{"type": "string"}
			required = append(required, "idempotency_key")
		}
		srv.AddTool(&mcp.Tool{Name: e.tool, Description: e.description, InputSchema: M{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args M
			raw := req.Params.Arguments
			if len(raw) > 0 && json.Unmarshal(raw, &args) != nil {
				return nil, fmt.Errorf("invalid arguments")
			}
			body, _ := args["body"].(map[string]any)
			if e.tool == "fq_search" && body != nil && body["limit"] == nil {
				body["limit"] = 10
			}
			out, status := c.invoke(ctx, e, args.str("id"), args.str("idempotency_key"), body)
			encoded, _ := json.Marshal(out)
			result := &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}, IsError: status >= 400}
			full, _ := json.Marshal(result)
			if len(full) > 32000 {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Result too large. Narrow fields or reduce limit."}}}, nil
			}
			return result, nil
		})
	}
	return srv
}
func usage(w io.Writer) {
	fmt.Fprintln(w, "factquay [command] [ID] [--stdin] [--idempotency-key KEY] [--json]")
	fmt.Fprintln(w, "Set FQ_URL and FQ_TOKEN. Supply one JSON object on stdin. * requires an idempotency key.")
	fmt.Fprintln(w, "records find COLLECTION [--eq FIELD=VALUE] [--limit N] [--fields A,B] [--cursor TOKEN]")
	fmt.Fprintln(w, "Other options: proposals create --dry-run, changes pull --subscription ID, jobs download ID --part N")
	fmt.Fprintln(w, "mcp (stdio) | operator only: migrate, init TENANT MODE, issue/rotate TENANT DOMAIN ACTOR ROLE")
	for _, e := range endpoints {
		name := e.cli
		if strings.Contains(e.path, "{id}") {
			name += " ID"
		}
		if e.writes() {
			name += " *"
		}
		fmt.Fprintf(w, "  %-28s %-6s %s\n", name, e.method, e.path)
	}
}

func readBody(r io.Reader, body *M, limit int64) bool {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	return err == nil && int64(len(raw)) <= limit && json.Unmarshal(raw, body) == nil && *body != nil
}

func cli(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage(os.Stdout)
		return 0
	}
	base := os.Getenv("FQ_URL")
	if base == "" {
		base = "http://127.0.0.1:8077"
	}
	c := client{base: base, token: os.Getenv("FQ_TOKEN")}
	if c.token == "" {
		fmt.Fprintln(os.Stderr, "set FQ_TOKEN")
		return 3
	}
	ctx := context.Background()
	if args[0] == "mcp" {
		if err := c.bridge(ctx).Run(ctx, &mcp.StdioTransport{}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 7
		}
		return 0
	}
	for _, e := range endpoints {
		n := len(strings.Fields(e.cli))
		if len(args) < n || strings.Join(args[:n], " ") != e.cli {
			continue
		}
		args = args[n:]
		body := M{}
		id, key := "", ""
		if len(args) > 0 && !strings.HasPrefix(args[0], "--") {
			if e.tool != "fq_search" && !strings.Contains(e.path, "{id}") {
				return 2
			}
			id = args[0]
			args = args[1:]
		}
		if e.tool == "fq_search" {
			body["collection"] = id
		}
		for len(args) > 0 {
			opt := args[0]
			args = args[1:]
			switch opt {
			case "--json":
				continue
			case "--stdin":
				limit := int64(256 << 10)
				if e.path == "ingest-batches" {
					limit = 1 << 20
				}
				if !readBody(os.Stdin, &body, limit) {
					return 2
				}
				continue
			case "--dry-run":
				if e.tool != "fq_propose" {
					return 2
				}
				e = byTool("fq_preview")
				continue
			}
			if len(args) == 0 {
				return 2
			}
			v := args[0]
			args = args[1:]
			switch opt {
			case "--idempotency-key":
				key = v
			case "--limit":
				limit, err := strconv.Atoi(v)
				if err != nil || limit < 1 {
					return 2
				}
				body["limit"] = limit
			case "--fields":
				body["fields"] = strings.Split(v, ",")
			case "--eq":
				k, val, ok := strings.Cut(v, "=")
				if !ok {
					return 2
				}
				if body["eq"] == nil {
					body["eq"] = M{}
				}
				f, ok := body["eq"].(M)
				if !ok {
					return 2
				}
				f[k] = val
			case "--part":
				body["part"] = v
			case "--subscription":
				body["subscription"] = v
			case "--cursor":
				body["cursor"] = v
			default:
				return 2
			}
		}
		out, status := c.invoke(ctx, e, id, key, body)
		_ = json.NewEncoder(os.Stdout).Encode(out)
		switch status {
		case 400, 413, 422:
			return 2
		case 401, 403:
			return 3
		case 404:
			return 4
		case 409:
			return 5
		case 410:
			return 6
		}
		if status >= 300 {
			return 7
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, "unknown command")
	return 2
}
func byTool(name string) endpoint {
	for _, e := range endpoints {
		if e.tool == name {
			return e
		}
	}
	panic("missing endpoint")
}
