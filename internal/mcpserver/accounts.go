package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bert-Oja/whatsapp-mcp/internal/tools"
)

const SingleAccountLabel = "default"

type AccountInfo struct {
	Account   string `json:"account"`
	Phone     string `json:"phone,omitempty"`
	Linked    bool   `json:"linked"`
	Connected bool   `json:"connected"`
}

type Backend struct {
	Reader       *tools.Reader
	Sender       tools.Sender
	StoreDir     string
	MediaBaseURL string
}

type Directory interface {
	Accounts() ([]AccountInfo, error)
	Backend(account string) (Backend, bool)
}

type singleAccount struct {
	backend Backend
}

func (d singleAccount) Accounts() ([]AccountInfo, error) {
	return []AccountInfo{{Account: SingleAccountLabel, Linked: true, Connected: true}}, nil
}

func (d singleAccount) Backend(string) (Backend, bool) { return d.backend, true }

type resolvedAccount struct {
	reader       *tools.Reader
	sender       tools.Sender
	requester    HistoryRequester
	storeDir     string
	mediaBaseURL string
}

func NormalizeLabel(label string) string {
	return strings.ToLower(strings.TrimSpace(label))
}

func accountInstructions(pairURL string) string {
	text := "One sign-in can hold several WhatsApp accounts. Call list_accounts to see their labels. Every tool takes an account argument, which may be left out only while exactly one account is linked. Sending always needs it."
	if pairURL != "" {
		text += " Accounts are linked, relinked and removed by the user at " + pairURL + "."
	}
	return text
}

func (s *Server) account(label string) (resolvedAccount, error) {
	return s.resolve(label, false)
}

func (s *Server) sendAccount(label string) (resolvedAccount, error) {
	return s.resolve(label, s.requireAccountToSend)
}

func (s *Server) resolve(label string, mustBeNamed bool) (resolvedAccount, error) {
	accounts, err := s.directory.Accounts()
	if err != nil {
		return resolvedAccount{}, fmt.Errorf("listing accounts: %w", err)
	}
	chosen, err := s.choose(accounts, NormalizeLabel(label), mustBeNamed)
	if err != nil {
		return resolvedAccount{}, err
	}
	backend, ok := s.directory.Backend(chosen)
	if !ok {
		return resolvedAccount{}, fmt.Errorf("the WhatsApp account %q is not connected right now%s", chosen, s.linkHint())
	}
	requester, _ := backend.Sender.(HistoryRequester)
	return resolvedAccount{
		reader:       backend.Reader,
		sender:       newGuard(backend.Sender, s.allowWrites),
		requester:    requester,
		storeDir:     backend.StoreDir,
		mediaBaseURL: backend.MediaBaseURL,
	}, nil
}

func (s *Server) choose(accounts []AccountInfo, label string, mustBeNamed bool) (string, error) {
	var linked []string
	for _, a := range accounts {
		if a.Linked {
			linked = append(linked, a.Account)
		}
	}
	if label == "" {
		switch {
		case len(linked) == 0:
			return "", fmt.Errorf("no WhatsApp account is linked%s", s.linkHint())
		case mustBeNamed:
			return "", fmt.Errorf("pass account to choose which WhatsApp account sends this; linked accounts: %s", strings.Join(linked, ", "))
		case len(linked) > 1:
			return "", fmt.Errorf("several WhatsApp accounts are linked, so pass account; linked accounts: %s", strings.Join(linked, ", "))
		}
		return linked[0], nil
	}
	for _, a := range accounts {
		if a.Account != label {
			continue
		}
		if !a.Linked {
			return "", fmt.Errorf("the WhatsApp account %q is not linked%s", label, s.linkHint())
		}
		return label, nil
	}
	if len(linked) == 0 {
		return "", fmt.Errorf("there is no WhatsApp account %q and none is linked%s", label, s.linkHint())
	}
	return "", fmt.Errorf("there is no WhatsApp account %q; linked accounts: %s", label, strings.Join(linked, ", "))
}

func (s *Server) linkHint() string {
	if s.pairURL == "" {
		return ""
	}
	return "; the user links accounts at " + s.pairURL
}

type listAccountsIn struct{}

type accountsResult struct {
	Accounts []AccountInfo `json:"accounts"`
	PairURL  string        `json:"pair_url,omitempty"`
}

func (s *Server) listAccounts(context.Context, *mcp.CallToolRequest, listAccountsIn) (*mcp.CallToolResult, accountsResult, error) {
	accounts, err := s.directory.Accounts()
	if err != nil {
		return nil, accountsResult{}, fmt.Errorf("listing accounts: %w", err)
	}
	if accounts == nil {
		accounts = []AccountInfo{}
	}
	return nil, accountsResult{Accounts: accounts, PairURL: s.pairURL}, nil
}
