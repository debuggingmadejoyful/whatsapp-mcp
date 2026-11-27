package auth

import (
	"errors"
	"testing"
)

func TestAccountsAreScopedToTheirTenant(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	alice, _, _ := store.AddTenant("alice")
	bob, _, _ := store.AddTenant("bob")

	personal, err := store.AddAccount(alice.ID, "  Personal ")
	if err != nil {
		t.Fatal(err)
	}
	if personal.Label != "personal" {
		t.Fatalf("label %q was not normalised", personal.Label)
	}
	if _, err := store.AddAccount(alice.ID, "personal"); !errors.Is(err, ErrLabelTaken) {
		t.Fatalf("duplicate label: %v", err)
	}
	if _, err := store.AddAccount(bob.ID, "personal"); err != nil {
		t.Fatalf("the same label under another tenant: %v", err)
	}
	for _, bad := range []string{"", "has space", "-leading", "way-too-long-a-label-for-one-whatsapp-account"} {
		if _, err := store.AddAccount(alice.ID, bad); !errors.Is(err, ErrBadLabel) {
			t.Errorf("label %q: %v", bad, err)
		}
	}

	if err := store.MarkAccountRemoved(bob.ID, personal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing through the wrong tenant: %v", err)
	}
	if err := store.MarkAccountRemoved(alice.ID, personal.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := store.Accounts(alice.ID); len(left) != 0 {
		t.Fatalf("removed account still listed: %+v", left)
	}
	if removed, _ := store.RemovedAccounts(alice.ID); len(removed) != 1 {
		t.Fatalf("removed accounts: %+v", removed)
	}
	if _, err := store.AddAccount(alice.ID, "personal"); err != nil {
		t.Fatalf("reusing a label whose account is being removed: %v", err)
	}
}

func TestAccountLimitPerTenant(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tenant, _, _ := store.AddTenant("alice")
	for i := 0; i < MaxAccountsPerTenant; i++ {
		if _, err := store.AddAccount(tenant.ID, string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AddAccount(tenant.ID, "one-more"); !errors.Is(err, ErrTooManyAccounts) {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestDeletingATenantDeletesItsAccounts(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tenant, _, _ := store.AddTenant("alice")
	store.AddAccount(tenant.ID, "personal")
	if err := store.DeleteTenant(tenant.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := store.Accounts(tenant.ID); len(left) != 0 {
		t.Fatalf("accounts outlived the tenant: %+v", left)
	}
}
