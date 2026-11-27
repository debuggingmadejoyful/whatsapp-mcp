package mcpserver

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bert-Oja/whatsapp-mcp/internal/tools"
)

type fakeDirectory struct {
	infos    []AccountInfo
	backends map[string]Backend
}

func (d *fakeDirectory) Accounts() ([]AccountInfo, error) { return d.infos, nil }

func (d *fakeDirectory) Backend(label string) (Backend, bool) {
	b, ok := d.backends[label]
	return b, ok
}

func accountDB(t *testing.T, chatName string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+chatName+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE chats (jid TEXT PRIMARY KEY, name TEXT, last_message_time TIMESTAMP);
		CREATE TABLE messages (id TEXT, chat_jid TEXT, sender TEXT, content TEXT,
			timestamp TIMESTAMP, is_from_me BOOLEAN, media_type TEXT, filename TEXT,
			url TEXT, media_key BLOB, file_sha256 BLOB, file_enc_sha256 BLOB,
			file_length INTEGER, PRIMARY KEY (id, chat_jid));
		INSERT INTO chats (jid, name, last_message_time) VALUES ('27820000000@s.whatsapp.net', ?, '2026-11-01 10:00:00');
	`, chatName); err != nil {
		t.Fatal(err)
	}
	return db
}

type accountsHarness struct {
	session   *mcp.ClientSession
	directory *fakeDirectory
	senders   map[string]*fakeSender
}

func newAccountsSession(t *testing.T, allowWrites bool, labels ...string) *accountsHarness {
	t.Helper()
	h := &accountsHarness{directory: &fakeDirectory{backends: map[string]Backend{}}, senders: map[string]*fakeSender{}}
	for _, label := range labels {
		sender := &fakeSender{}
		h.senders[label] = sender
		h.directory.infos = append(h.directory.infos, AccountInfo{Account: label, Linked: true, Connected: true})
		h.directory.backends[label] = Backend{
			Reader:       tools.NewReader(accountDB(t, "chat of "+label)),
			Sender:       sender,
			StoreDir:     "/tmp",
			MediaBaseURL: "https://mcp.example.com/whatsapp/media/id-" + label,
		}
	}
	srv := NewForAccounts(h.directory, Options{AllowWrites: allowWrites, PairURL: "https://mcp.example.com/whatsapp/pair"})
	ctx := context.Background()
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	h.session = session
	return h
}

func (h *accountsHarness) call(t *testing.T, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError
}

func TestSingleLinkedAccountNeedsNoAccountArgument(t *testing.T) {
	h := newAccountsSession(t, false, "personal")
	text, isErr := h.call(t, "list_chats", map[string]any{})
	if isErr || !strings.Contains(text, "chat of personal") {
		t.Fatalf("unexpected result (error %v): %s", isErr, text)
	}
}

func TestSeveralAccountsRequireTheAccountArgument(t *testing.T) {
	h := newAccountsSession(t, false, "personal", "work")
	text, isErr := h.call(t, "list_chats", map[string]any{})
	if !isErr || !strings.Contains(text, "personal, work") {
		t.Fatalf("expected an error naming both accounts, got (error %v): %s", isErr, text)
	}
}

func TestAccountArgumentSelectsThatAccountsStore(t *testing.T) {
	h := newAccountsSession(t, false, "personal", "work")
	for _, label := range []string{"personal", "work"} {
		text, isErr := h.call(t, "list_chats", map[string]any{"account": strings.ToUpper(label)})
		if isErr || !strings.Contains(text, "chat of "+label) {
			t.Fatalf("%s: unexpected result (error %v): %s", label, isErr, text)
		}
		other := "work"
		if label == "work" {
			other = "personal"
		}
		if strings.Contains(text, "chat of "+other) {
			t.Fatalf("%s leaked the other account's chat: %s", label, text)
		}
	}
}

func TestUnknownAndUnlinkedAccountsAreRefused(t *testing.T) {
	h := newAccountsSession(t, false, "personal")
	h.directory.infos = append(h.directory.infos, AccountInfo{Account: "work"})

	text, isErr := h.call(t, "list_chats", map[string]any{"account": "nope"})
	if !isErr || !strings.Contains(text, `no WhatsApp account "nope"`) {
		t.Fatalf("unknown account: (error %v) %s", isErr, text)
	}
	text, isErr = h.call(t, "list_chats", map[string]any{"account": "work"})
	if !isErr || !strings.Contains(text, "not linked") || !strings.Contains(text, "https://mcp.example.com/whatsapp/pair") {
		t.Fatalf("unlinked account: (error %v) %s", isErr, text)
	}
}

func TestNoLinkedAccountPointsAtThePairingPage(t *testing.T) {
	h := newAccountsSession(t, false)
	text, isErr := h.call(t, "list_chats", map[string]any{})
	if !isErr || !strings.Contains(text, "https://mcp.example.com/whatsapp/pair") {
		t.Fatalf("expected the pairing page, got (error %v): %s", isErr, text)
	}
	text, isErr = h.call(t, "list_accounts", map[string]any{})
	if isErr || !strings.Contains(text, `"accounts":[]`) || !strings.Contains(text, "https://mcp.example.com/whatsapp/pair") {
		t.Fatalf("list_accounts: (error %v) %s", isErr, text)
	}
}

func TestSendingAlwaysNeedsAnAccountEvenWithOneLinked(t *testing.T) {
	h := newAccountsSession(t, true, "personal")
	text, isErr := h.call(t, "send_message", map[string]any{"recipient": "27820000000", "message": "hi"})
	if !isErr || !strings.Contains(text, "pass account") {
		t.Fatalf("expected a refusal, got (error %v): %s", isErr, text)
	}
	if h.senders["personal"].lastRecipient != "" {
		t.Fatal("a message was sent without an account being named")
	}
}

func TestSendingGoesOutFromTheNamedAccountOnly(t *testing.T) {
	h := newAccountsSession(t, true, "personal", "work")
	text, isErr := h.call(t, "send_message", map[string]any{"account": "work", "recipient": "27820000000", "message": "hi"})
	if isErr {
		t.Fatalf("send failed: %s", text)
	}
	if h.senders["work"].lastMessage != "hi" || h.senders["personal"].lastRecipient != "" {
		t.Fatalf("sent from the wrong account: work %+v personal %+v", h.senders["work"], h.senders["personal"])
	}
}

func TestReadOnlyAccountsCannotSend(t *testing.T) {
	h := newAccountsSession(t, false, "personal")
	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: "send_message", Arguments: map[string]any{"account": "personal", "recipient": "27820000000", "message": "hi"}})
	if err == nil && !res.IsError {
		t.Fatal("send_message succeeded in read-only mode")
	}
	if h.senders["personal"].lastRecipient != "" {
		t.Fatal("a message reached the sender in read-only mode")
	}
}

func TestDownloadMediaURLCarriesTheAccount(t *testing.T) {
	h := newAccountsSession(t, false, "personal", "work")
	text, isErr := h.call(t, "download_media", map[string]any{"account": "work", "message_id": "m1", "chat_jid": "27820000000@s.whatsapp.net"})
	if isErr || !strings.Contains(text, "https://mcp.example.com/whatsapp/media/id-work/image_1.jpg") {
		t.Fatalf("unexpected result (error %v): %s", isErr, text)
	}
}

func TestAccountLinkedLaterIsUsableInTheSameSession(t *testing.T) {
	h := newAccountsSession(t, false)
	if _, isErr := h.call(t, "list_chats", map[string]any{}); !isErr {
		t.Fatal("expected an error before any account is linked")
	}
	h.directory.infos = []AccountInfo{{Account: "personal", Linked: true, Connected: true}}
	h.directory.backends["personal"] = Backend{Reader: tools.NewReader(accountDB(t, "chat of personal")), Sender: &fakeSender{}}
	text, isErr := h.call(t, "list_chats", map[string]any{})
	if isErr || !strings.Contains(text, "chat of personal") {
		t.Fatalf("account linked mid-session was not picked up (error %v): %s", isErr, text)
	}
}
