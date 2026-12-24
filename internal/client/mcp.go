package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (c Client) Bridge(ctx context.Context) *mcp.Server {

	who, _ := c.Invoke(ctx, ByTool("fq_context"), "", "", nil)
	return c.Tools(who)
}

func (c Client) Tools(who M) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "factquay", Version: "0.1.0"}, nil)
	for _, e := range endpoints {
		if e.tool == "" || e.tool == "fq_aggregate" && who.Str("role") != "manager" {
			continue
		}
		if e.writes() && who.Str("role") != "analyst" {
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
			out, status := c.Invoke(ctx, e, args.Str("id"), args.Str("idempotency_key"), body)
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
