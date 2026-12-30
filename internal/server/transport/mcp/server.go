// Package mcptransport exposes stateless Streamable HTTP. A browser cookie
// or a previous MCP initialization never grants access to an execution.
package mcptransport

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"loom/internal/server/collaboration/member/ai"
)

type Binder interface{ BindSender(token string) ai.Sender }
type senderKey struct{}

func New(b Binder, description string) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "loom", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "send_message", Description: description},
		func(ctx context.Context, _ *mcp.CallToolRequest, in arguments) (*mcp.CallToolResult, ai.Receipt, error) {
			send, ok := ctx.Value(senderKey{}).(ai.Sender)
			if !ok || send == nil {
				return nil, ai.Receipt{}, errors.New("missing sender")
			}
			receipt, err := send(ctx, ai.Send{Operation: in.Operation, Recipients: in.To, Text: in.Text})
			return nil, receipt, err
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var send ai.Sender
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if ok && len(r.Header.Values("Authorization")) == 1 && strings.EqualFold(scheme, "Bearer") && token != "" {
			send = b.BindSender(token)
		}
		if send == nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "invalid execution grant", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), senderKey{}, send)))
	})
}

type arguments struct {
	Operation string   `json:"operation_id" jsonschema:"Unique action ID within this run. Reuse only for retries."`
	To        []string `json:"to" jsonschema:"Exact member IDs, one authorized session ID, or [] to post without delivery."`
	Text      string   `json:"text" jsonschema:"Complete literal text sent to every recipient."`
}
