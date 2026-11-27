package tenant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/Bert-Oja/whatsapp-mcp/internal/auth"
)

func newTestManager(t *testing.T) (*Manager, *auth.Store, string) {
	t.Helper()
	root := t.TempDir()
	store, err := auth.OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m := NewManager(context.Background(), Options{
		Root:         root,
		Store:        store,
		Logger:       waLog.Noop,
		MediaBaseURL: "https://example.com/whatsapp/media",
		PairURL:      "https://example.com/whatsapp/pair",
	})
	return m, store, root
}

func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLegacyTenantDataMovesIntoAMainAccount(t *testing.T) {
	m, store, root := newTestManager(t)
	tenant, _, _ := store.AddTenant("dovi")
	tenantDir := Dir(root, tenant.ID)
	legacy := []string{"whatsapp.db", "whatsapp.db-wal", "whatsapp.db-shm", "messages.db", "messages.db-wal"}
	writeFiles(t, tenantDir, legacy...)
	writeFiles(t, filepath.Join(tenantDir, "120363024336045436@g.us"), "ABC_photo.jpg")

	if err := m.migrateLegacyLayout(tenant); err != nil {
		t.Fatal(err)
	}

	accounts, _ := store.Accounts(tenant.ID)
	if len(accounts) != 1 || accounts[0].Label != MigratedLabel {
		t.Fatalf("accounts after migration: %+v", accounts)
	}
	accountDir := AccountDir(root, tenant.ID, accounts[0].ID)
	for _, name := range append(legacy, "120363024336045436@g.us/ABC_photo.jpg") {
		if _, err := os.Stat(filepath.Join(accountDir, name)); err != nil {
			t.Errorf("%s did not arrive in the account directory", name)
		}
	}
	left, _ := os.ReadDir(tenantDir)
	if len(left) != 1 || left[0].Name() != "accounts" {
		t.Fatalf("tenant directory still holds %v", left)
	}

	if err := m.migrateLegacyLayout(tenant); err != nil {
		t.Fatal(err)
	}
	if again, _ := store.Accounts(tenant.ID); len(again) != 1 {
		t.Fatalf("a second pass created another account: %+v", again)
	}
}

func TestInterruptedMigrationResumesIntoTheSameAccount(t *testing.T) {
	m, store, root := newTestManager(t)
	tenant, _, _ := store.AddTenant("dovi")
	main, _ := store.AddAccount(tenant.ID, MigratedLabel)
	writeFiles(t, AccountDir(root, tenant.ID, main.ID), "whatsapp.db")
	writeFiles(t, Dir(root, tenant.ID), "messages.db")

	if err := m.migrateLegacyLayout(tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(AccountDir(root, tenant.ID, main.ID), "messages.db")); err != nil {
		t.Fatal("the remaining file was not moved next to the session")
	}
	if accounts, _ := store.Accounts(tenant.ID); len(accounts) != 1 {
		t.Fatalf("accounts: %+v", accounts)
	}
}

func TestTenantWithoutLegacyDataGetsNoAccount(t *testing.T) {
	m, store, _ := newTestManager(t)
	tenant, _, _ := store.AddTenant("new")
	if err := m.migrateLegacyLayout(tenant); err != nil {
		t.Fatal(err)
	}
	if accounts, _ := store.Accounts(tenant.ID); len(accounts) != 0 {
		t.Fatalf("accounts: %+v", accounts)
	}
}

func TestUnlinkedAccountsAreListedButNotServed(t *testing.T) {
	m, store, _ := newTestManager(t)
	tenant, _, _ := store.AddTenant("dovi")
	id, err := m.AddAccount(tenant.ID, "Work")
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := m.Accounts(tenant.ID)
	if err != nil || len(accounts) != 1 || accounts[0].ID != id || accounts[0].Label != "work" || accounts[0].Linked {
		t.Fatalf("accounts %+v, err %v", accounts, err)
	}
	if m.Paired(tenant.ID) {
		t.Fatal("tenant reported as paired with no linked account")
	}
	if st := m.PairingStatus(tenant.ID, id); st.State != "idle" {
		t.Fatalf("state %q", st.State)
	}
	if _, ok := m.StoreDir(tenant.ID, id); ok {
		t.Fatal("an unlinked account has a store dir")
	}
}

func TestPairingIsRefusedForAnotherTenantsAccount(t *testing.T) {
	m, store, _ := newTestManager(t)
	owner, _, _ := store.AddTenant("owner")
	other, _, _ := store.AddTenant("other")
	id, _ := m.AddAccount(owner.ID, "personal")
	if err := m.StartPairing(other.ID, id, ""); err == nil {
		t.Fatal("pairing started on an account the tenant does not own")
	}
	if err := m.RemoveAccount(other.ID, id); err == nil {
		t.Fatal("an account was removed by a tenant that does not own it")
	}
}

func TestRemovingAnAccountDeletesItsDataOnly(t *testing.T) {
	m, store, root := newTestManager(t)
	tenant, _, _ := store.AddTenant("dovi")
	keep, _ := store.AddAccount(tenant.ID, "personal")
	drop, _ := store.AddAccount(tenant.ID, "work")
	writeFiles(t, AccountDir(root, tenant.ID, keep.ID), "messages.db")
	writeFiles(t, AccountDir(root, tenant.ID, drop.ID), "messages.db")

	if err := store.MarkAccountRemoved(tenant.ID, drop.ID); err != nil {
		t.Fatal(err)
	}
	m.ensureTenant(tenant)

	if _, err := os.Stat(AccountDir(root, tenant.ID, drop.ID)); !os.IsNotExist(err) {
		t.Fatal("the removed account's data is still on disk")
	}
	if _, err := os.Stat(filepath.Join(AccountDir(root, tenant.ID, keep.ID), "messages.db")); err != nil {
		t.Fatal("the other account's data was touched")
	}
	if removed, _ := store.RemovedAccounts(tenant.ID); len(removed) != 0 {
		t.Fatalf("removed account row was kept: %+v", removed)
	}
}

func TestTenantServerIsStableAndPointsUnlinkedTenantsAtThePairingPage(t *testing.T) {
	m, store, _ := newTestManager(t)
	tenant, _, _ := store.AddTenant("dovi")
	srv := m.Server(tenant.ID)
	if srv != m.Server(tenant.ID) {
		t.Fatal("a tenant got a different server on the second call")
	}

	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_chats", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError || !strings.Contains(text, "https://example.com/whatsapp/pair") {
		t.Fatalf("expected an error naming the pairing page, got: %s", text)
	}
}
