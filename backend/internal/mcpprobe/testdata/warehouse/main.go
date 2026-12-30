// A two-tool, read-only MCP server for offline deployment checks. Build with
// -ldflags '-X main.transport=streamable-http' for the loopback HTTP variant.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var transport = "stdio"

const schema = `{"type":"object","properties":{"sku":{"type":"string","enum":["A","B"]}},"required":["sku"],"additionalProperties":false}`

func main() {
	s := mcp.NewServer(&mcp.Implementation{Name: "warehouse", Version: "1.0.0"}, &mcp.ServerOptions{Logger: slog.New(slog.DiscardHandler)})
	for name, values := range map[string]map[string]string{
		"stock":    {"A": "库存 16", "B": "库存 8"},
		"location": {"A": "库位 A-01", "B": "库位 B-02"},
	} {
		s.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(schema)},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var args map[string]string
				if json.Unmarshal(req.Params.Arguments, &args) != nil || len(args) != 1 || values[args["sku"]] == "" {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "无效的物料编号"}}}, nil
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: values[args["sku"]]}}}, nil
			})
	}
	switch transport {
	case "stdio":
		if s.Run(context.Background(), &mcp.StdioTransport{MaxLineLength: 64 << 10}) != nil {
			os.Exit(1)
		}
	case "streamable-http":
		mux := http.NewServeMux()
		mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
			&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 64 << 10}))
		server := &http.Server{Addr: "127.0.0.1:8080", Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
		if server.ListenAndServe() != nil {
			os.Exit(1)
		}
	default:
		os.Exit(1)
	}
}
