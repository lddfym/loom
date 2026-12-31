// Package mcptransport exposes stateless Streamable HTTP. A browser cookie
// or a previous MCP initialization never grants access to an execution.
package mcptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"loom/internal/server/collaboration/member/ai"
)

type Binder interface {
	BindSender(token string) ai.SendingTool
}
type senderKey struct{}

func sendingServer(spec ai.SendTool) *mcp.Server {
	typ := reflect.TypeOf(spec.NewArguments())
	if typ.Kind() != reflect.Pointer || typ.Elem().Kind() != reflect.Struct {
		panic("send arguments must be a pointer to a struct")
	}
	schema, err := jsonschema.ForType(typ.Elem(), nil)
	if err != nil {
		panic(err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "loom", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "send_message", Description: spec.Description, InputSchema: schema},
		func(ctx context.Context, _ *mcp.CallToolRequest, in json.RawMessage) (*mcp.CallToolResult, ai.Receipt, error) {
			tool, ok := ctx.Value(senderKey{}).(ai.SendingTool)
			send := tool.Send
			if !ok || send == nil {
				return nil, ai.Receipt{}, errors.New("missing sender")
			}
			args := spec.NewArguments()
			if err := json.Unmarshal(in, args); err != nil {
				return nil, ai.Receipt{}, err
			}
			cmd, err := args.Command()
			if err != nil {
				return nil, ai.Receipt{}, err
			}
			receipt, err := send(ctx, cmd)
			return nil, receipt, err
		})
	return server
}

func New(b Binder, tools map[string]ai.SendTool) http.Handler {
	servers := make(map[string]*mcp.Server, len(tools))
	for version, spec := range tools {
		servers[version] = sendingServer(spec)
	}
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return servers[r.Context().Value(senderKey{}).(ai.SendingTool).Interaction]
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var tool ai.SendingTool
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if ok && len(r.Header.Values("Authorization")) == 1 && strings.EqualFold(scheme, "Bearer") && token != "" {
			tool = b.BindSender(token)
		}
		if tool.Send == nil || servers[tool.Interaction] == nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "invalid execution grant", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), senderKey{}, tool)))
	})
}
