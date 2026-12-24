package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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

func CLI(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage(os.Stdout)
		return 0
	}
	base := os.Getenv("FQ_URL")
	if base == "" {
		base = "http://127.0.0.1:8077"
	}
	c := Client{base: base, token: os.Getenv("FQ_TOKEN")}
	if c.token == "" {
		fmt.Fprintln(os.Stderr, "set FQ_TOKEN")
		return 3
	}
	ctx := context.Background()
	if args[0] == "mcp" {
		if err := c.Bridge(ctx).Run(ctx, &mcp.StdioTransport{}); err != nil {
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
				e = ByTool("fq_preview")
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
				if filters, ok := body["eq"].(map[string]any); ok {
					body["eq"] = M(filters)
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
		out, status := c.Invoke(ctx, e, id, key, body)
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
