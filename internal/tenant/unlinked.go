package tenant

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type statusInput struct{}

type statusOutput struct {
	Linked  bool   `json:"linked"`
	Message string `json:"message"`
	PairURL string `json:"pair_url"`
}

func unlinkedServer(pairURL string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "whatsapp", Version: "0.4.0"}, &mcp.ServerOptions{
		Instructions: "No WhatsApp account is linked to this sign-in yet. Ask the user to open " + pairURL + " and link their WhatsApp, then reconnect.",
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "whatsapp_status",
		Description: "Report whether a WhatsApp account is linked to this sign-in, and where to link one.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *mcp.CallToolRequest, statusInput) (*mcp.CallToolResult, statusOutput, error) {
		return nil, statusOutput{
			Message: "No WhatsApp account is linked. Open the pairing page, sign in with your access key, scan the QR code, then reconnect this MCP server.",
			PairURL: pairURL,
		}, nil
	})
	return srv
}
