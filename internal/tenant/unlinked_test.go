package tenant

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUnlinkedServerPointsAtPairingPage(t *testing.T) {
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := unlinkedServer("https://example.com/whatsapp/pair").Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "whatsapp_status" {
		t.Fatalf("tools: %+v", list.Tools)
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "whatsapp_status", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "https://example.com/whatsapp/pair") {
		t.Fatalf("result does not name the pairing page: %s", text)
	}
}

func TestManagerServesUnlinkedServerForUnknownTenant(t *testing.T) {
	m := NewManager(context.Background(), Options{PairURL: "https://example.com/whatsapp/pair"})
	if m.Server("nobody") == nil {
		t.Fatal("expected a server")
	}
	if m.Paired("nobody") {
		t.Fatal("unknown tenant reported as paired")
	}
	if st := m.PairingStatus("nobody"); st.State != "idle" {
		t.Fatalf("state %q", st.State)
	}
	if _, ok := m.StoreDir("nobody"); ok {
		t.Fatal("unknown tenant has a store dir")
	}
}
