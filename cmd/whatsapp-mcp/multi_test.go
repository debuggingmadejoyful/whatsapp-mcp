package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeSegment(t *testing.T) {
	for _, s := range []string{"", ".", "..", "a/b", `a\b`, "a\x00"} {
		if safeSegment(s) {
			t.Errorf("%q accepted", s)
		}
	}
	for _, s := range []string{"123@s.whatsapp.net", "ABC_photo.jpg"} {
		if !safeSegment(s) {
			t.Errorf("%q rejected", s)
		}
	}
}

func TestAdoptRootMovesSessionMessagesAndMedia(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"whatsapp.db", "whatsapp.db-wal", "messages.db", "auth.db", "notes.txt"} {
		os.WriteFile(filepath.Join(root, f), []byte("x"), 0o600)
	}
	os.MkdirAll(filepath.Join(root, "123@s.whatsapp.net"), 0o700)
	os.MkdirAll(filepath.Join(root, "tenants", "other"), 0o700)

	dest := filepath.Join(root, "tenants", "new")
	moved, err := adoptRoot(root, dest)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 4 {
		t.Fatalf("moved %d entries, want 4", moved)
	}
	for _, f := range []string{"whatsapp.db", "whatsapp.db-wal", "messages.db", "123@s.whatsapp.net"} {
		if _, err := os.Stat(filepath.Join(dest, f)); err != nil {
			t.Errorf("%s not moved", f)
		}
	}
	for _, f := range []string{"auth.db", "notes.txt", "tenants/other"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("%s should have stayed", f)
		}
	}
}

func TestAdoptRootNeedsASession(t *testing.T) {
	if _, err := adoptRoot(t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("expected an error without whatsapp.db")
	}
}
