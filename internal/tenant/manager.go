package tenant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/Bert-Oja/whatsapp-mcp/internal/auth"
	"github.com/Bert-Oja/whatsapp-mcp/internal/mcpserver"
	"github.com/Bert-Oja/whatsapp-mcp/internal/tools"
	"github.com/Bert-Oja/whatsapp-mcp/internal/wabridge"
)

const pairingTimeout = 3 * time.Minute

type Options struct {
	Root         string
	Store        *auth.Store
	Logger       waLog.Logger
	AllowWrites  bool
	MediaBaseURL string
	PairURL      string
}

type entry struct {
	id       string
	name     string
	accounts map[string]*account
	server   *mcp.Server
}

type account struct {
	id      string
	label   string
	bridge  *wabridge.Bridge
	reader  *tools.Reader
	cancel  context.CancelFunc
	pairing *pairing
}

func (a *account) linked() bool {
	return a.bridge != nil && a.bridge.Client.Store.ID != nil
}

func (a *account) phone() string {
	if !a.linked() {
		return ""
	}
	return a.bridge.Client.Store.ID.User
}

type pairing struct {
	mu     sync.Mutex
	status auth.PairingStatus
	cancel context.CancelFunc
	bridge *wabridge.Bridge
}

func (p *pairing) set(update func(*auth.PairingStatus)) {
	p.mu.Lock()
	update(&p.status)
	p.mu.Unlock()
}

func (p *pairing) get() auth.PairingStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *pairing) stop() {
	p.cancel()
	p.mu.Lock()
	bridge := p.bridge
	p.bridge = nil
	p.mu.Unlock()
	if bridge != nil {
		bridge.Close()
	}
}

type Manager struct {
	opts    Options
	ctx     context.Context
	mu      sync.Mutex
	tenants map[string]*entry
}

func NewManager(ctx context.Context, opts Options) *Manager {
	return &Manager{opts: opts, ctx: ctx, tenants: map[string]*entry{}}
}

func (m *Manager) accountDir(tenantID, accountID string) string {
	return AccountDir(m.opts.Root, tenantID, accountID)
}

func (m *Manager) logger(tenantName, label string) waLog.Logger {
	return m.opts.Logger.Sub(tenantName + "/" + label)
}

func (m *Manager) Run() {
	m.reconcile()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			m.closeAll()
			return
		case <-ticker.C:
			m.reconcile()
		}
	}
}

func (m *Manager) reconcile() {
	tenants, err := m.opts.Store.Tenants()
	if err != nil {
		m.opts.Logger.Errorf("list tenants: %v", err)
		return
	}
	for _, t := range tenants {
		switch t.Status {
		case auth.StatusActive:
			m.ensureTenant(t)
		case auth.StatusDisabled:
			m.detachTenant(t.ID)
		case auth.StatusRemoved:
			m.removeTenant(t)
		}
	}
}

func (m *Manager) ensureTenant(t auth.Tenant) {
	m.mu.Lock()
	m.entryLocked(t.ID).name = t.Name
	m.mu.Unlock()

	if err := m.migrateLegacyLayout(t); err != nil {
		m.opts.Logger.Errorf("move %s to the per-account layout: %v", t.Name, err)
		return
	}
	removed, err := m.opts.Store.RemovedAccounts(t.ID)
	if err != nil {
		m.opts.Logger.Errorf("list removed accounts for %s: %v", t.Name, err)
		return
	}
	for _, a := range removed {
		m.removeAccount(t.Name, a)
	}
	accounts, err := m.opts.Store.Accounts(t.ID)
	if err != nil {
		m.opts.Logger.Errorf("list accounts for %s: %v", t.Name, err)
		return
	}
	for _, a := range accounts {
		m.ensureAccount(t, a)
	}
}

func (m *Manager) migrateLegacyLayout(t auth.Tenant) error {
	tenantDir := Dir(m.opts.Root, t.ID)
	if !HoldsAccountData(tenantDir, accountsDirName) {
		return nil
	}
	target, err := m.migrationTarget(t.ID)
	if err != nil {
		return err
	}
	moved, err := MoveAccountData(tenantDir, m.accountDir(t.ID, target.ID), accountsDirName)
	if err != nil {
		return err
	}
	m.opts.Logger.Infof("Moved %d entries for %s into account %s", moved, t.Name, target.Label)
	return nil
}

func (m *Manager) migrationTarget(tenantID string) (auth.Account, error) {
	accounts, err := m.opts.Store.Accounts(tenantID)
	if err != nil {
		return auth.Account{}, err
	}
	for _, a := range accounts {
		if a.Label == MigratedLabel {
			return a, nil
		}
	}
	return m.opts.Store.AddAccount(tenantID, MigratedLabel)
}

func (m *Manager) entryLocked(tenantID string) *entry {
	e, ok := m.tenants[tenantID]
	if !ok {
		e = &entry{id: tenantID, name: tenantID, accounts: map[string]*account{}}
		m.tenants[tenantID] = e
	}
	return e
}

func (m *Manager) accountLocked(tenantID string, a auth.Account) *account {
	e := m.entryLocked(tenantID)
	ac, ok := e.accounts[a.ID]
	if !ok {
		ac = &account{id: a.ID}
		e.accounts[a.ID] = ac
	}
	ac.label = a.Label
	return ac
}

func (m *Manager) ensureAccount(t auth.Tenant, a auth.Account) {
	m.mu.Lock()
	ac := m.accountLocked(t.ID, a)
	needsConnect := ac.bridge == nil && ac.pairing == nil
	m.mu.Unlock()

	dir := m.accountDir(t.ID, a.ID)
	if !needsConnect || !HasSession(dir) {
		return
	}
	bridge, err := wabridge.Open(dir, m.logger(t.Name, a.Label))
	if err != nil {
		m.opts.Logger.Errorf("open bridge for %s/%s: %v", t.Name, a.Label, err)
		return
	}
	if bridge.Client.Store.ID == nil {
		bridge.Close()
		return
	}
	if _, err := bridge.Connect(m.ctx, wabridge.PairingOptions{}); err != nil {
		m.opts.Logger.Errorf("connect %s/%s: %v", t.Name, a.Label, err)
		bridge.Close()
		return
	}
	m.attach(t.ID, a.ID, bridge)
}

func (m *Manager) attach(tenantID, accountID string, bridge *wabridge.Bridge) {
	ctx, cancel := context.WithCancel(m.ctx)

	m.mu.Lock()
	e, ok := m.tenants[tenantID]
	var ac *account
	if ok {
		ac = e.accounts[accountID]
	}
	if ac == nil || ac.bridge != nil {
		m.mu.Unlock()
		cancel()
		bridge.Close()
		return
	}
	ac.bridge = bridge
	ac.reader = tools.NewReader(bridge.Store.DB())
	ac.cancel = cancel
	name := e.name + "/" + ac.label
	m.mu.Unlock()

	m.opts.Logger.Infof("WhatsApp attached for %s", name)

	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(45 * time.Second):
		}
		bridge.CanonicalizeChats(ctx)
	}()
	go bridge.RefreshPlaceholderNames(ctx)
	go func() {
		select {
		case <-ctx.Done():
		case <-bridge.LoggedOut:
			m.opts.Logger.Warnf("WhatsApp session for %s ended; the account must be linked again", name)
			m.detachAccount(tenantID, accountID, false)
		}
	}()
}

func (m *Manager) detachAccount(tenantID, accountID string, logout bool) {
	m.mu.Lock()
	var ac *account
	if e, ok := m.tenants[tenantID]; ok {
		ac = e.accounts[accountID]
	}
	if ac == nil {
		m.mu.Unlock()
		return
	}
	bridge, cancel, p, label := ac.bridge, ac.cancel, ac.pairing, ac.label
	ac.bridge, ac.reader, ac.cancel, ac.pairing = nil, nil, nil, nil
	m.mu.Unlock()

	if p != nil {
		p.stop()
	}
	if cancel != nil {
		cancel()
	}
	if bridge != nil {
		if logout && bridge.Client.IsLoggedIn() {
			ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
			if err := bridge.Client.Logout(ctx); err != nil {
				m.opts.Logger.Warnf("logout %s: %v", label, err)
			}
			done()
		}
		bridge.Close()
	}
}

func (m *Manager) accountIDs(tenantID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[tenantID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(e.accounts))
	for id := range e.accounts {
		ids = append(ids, id)
	}
	return ids
}

func (m *Manager) detachTenant(tenantID string) {
	for _, accountID := range m.accountIDs(tenantID) {
		m.detachAccount(tenantID, accountID, false)
	}
}

func (m *Manager) removeAccount(tenantName string, a auth.Account) {
	m.logoutForRemoval(tenantName, a)
	m.mu.Lock()
	if e, ok := m.tenants[a.TenantID]; ok {
		delete(e.accounts, a.ID)
	}
	m.mu.Unlock()
	if err := os.RemoveAll(m.accountDir(a.TenantID, a.ID)); err != nil {
		m.opts.Logger.Errorf("remove data for %s/%s: %v", tenantName, a.Label, err)
		return
	}
	if err := m.opts.Store.DeleteAccount(a.ID); err != nil {
		m.opts.Logger.Errorf("delete account %s/%s: %v", tenantName, a.Label, err)
		return
	}
	m.opts.Logger.Infof("Removed account %s/%s and its data", tenantName, a.Label)
}

func (m *Manager) logoutForRemoval(tenantName string, a auth.Account) {
	m.mu.Lock()
	ac := m.accountLocked(a.TenantID, a)
	attached := ac.bridge != nil
	m.mu.Unlock()

	dir := m.accountDir(a.TenantID, a.ID)
	if !attached && HasSession(dir) {
		m.connectForLogout(tenantName, a, dir)
	}
	m.detachAccount(a.TenantID, a.ID, true)
}

func (m *Manager) connectForLogout(tenantName string, a auth.Account, dir string) {
	bridge, err := wabridge.Open(dir, m.logger(tenantName, a.Label))
	if err != nil {
		return
	}
	if bridge.Client.Store.ID == nil {
		bridge.Close()
		return
	}
	if _, err := bridge.Connect(m.ctx, wabridge.PairingOptions{}); err != nil {
		bridge.Close()
		return
	}
	_ = bridge.WaitConnected(15 * time.Second)
	m.mu.Lock()
	ac := m.accountLocked(a.TenantID, a)
	if ac.bridge != nil {
		m.mu.Unlock()
		bridge.Close()
		return
	}
	ac.bridge = bridge
	m.mu.Unlock()
}

func (m *Manager) removeTenant(t auth.Tenant) {
	var accounts []auth.Account
	for _, list := range []func(string) ([]auth.Account, error){m.opts.Store.Accounts, m.opts.Store.RemovedAccounts} {
		found, err := list(t.ID)
		if err != nil {
			m.opts.Logger.Errorf("list accounts for %s: %v", t.Name, err)
			return
		}
		accounts = append(accounts, found...)
	}
	for _, a := range accounts {
		m.removeAccount(t.Name, a)
	}
	m.mu.Lock()
	delete(m.tenants, t.ID)
	m.mu.Unlock()
	if err := os.RemoveAll(Dir(m.opts.Root, t.ID)); err != nil {
		m.opts.Logger.Errorf("remove data for %s: %v", t.Name, err)
		return
	}
	if err := m.opts.Store.DeleteTenant(t.ID); err != nil {
		m.opts.Logger.Errorf("delete tenant %s: %v", t.Name, err)
		return
	}
	m.opts.Logger.Infof("Removed tenant %s and its data", t.Name)
}

func (m *Manager) closeAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.tenants))
	for id := range m.tenants {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.detachTenant(id)
	}
}

func (m *Manager) Server(tenantID string) *mcp.Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entryLocked(tenantID)
	if e.server == nil {
		e.server = mcpserver.NewForAccounts(directory{manager: m, tenantID: tenantID}, mcpserver.Options{
			AllowWrites: m.opts.AllowWrites,
			PairURL:     m.opts.PairURL,
		})
	}
	return e.server
}

func (m *Manager) StoreDir(tenantID, accountID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[tenantID]
	if !ok {
		return "", false
	}
	ac, ok := e.accounts[accountID]
	if !ok || ac.bridge == nil {
		return "", false
	}
	return ac.bridge.Store.Dir(), true
}

func (m *Manager) Connected() (connected, total int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.tenants {
		for _, ac := range e.accounts {
			total++
			if ac.bridge != nil && ac.bridge.Client.IsConnected() {
				connected++
			}
		}
	}
	return connected, total
}

func (m *Manager) Paired(tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[tenantID]
	if !ok {
		return false
	}
	for _, ac := range e.accounts {
		if ac.linked() {
			return true
		}
	}
	return false
}

func (m *Manager) Accounts(tenantID string) ([]auth.AccountStatus, error) {
	stored, err := m.opts.Store.Accounts(tenantID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]auth.AccountStatus, 0, len(stored))
	for _, a := range stored {
		ac := m.accountLocked(tenantID, a)
		out = append(out, auth.AccountStatus{
			ID:        a.ID,
			Label:     a.Label,
			Phone:     ac.phone(),
			Linked:    ac.linked(),
			Connected: ac.bridge != nil && ac.bridge.Client.IsConnected(),
		})
	}
	return out, nil
}

func (m *Manager) AddAccount(tenantID, label string) (string, error) {
	if _, err := m.lookupActive(tenantID); err != nil {
		return "", err
	}
	a, err := m.opts.Store.AddAccount(tenantID, label)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.accountLocked(tenantID, a)
	m.mu.Unlock()
	return a.ID, nil
}

func (m *Manager) RemoveAccount(tenantID, accountID string) error {
	t, err := m.lookupActive(tenantID)
	if err != nil {
		return err
	}
	a, err := m.lookupAccount(tenantID, accountID)
	if err != nil {
		return err
	}
	if err := m.opts.Store.MarkAccountRemoved(tenantID, accountID); err != nil {
		return err
	}
	go m.removeAccount(t.Name, a)
	return nil
}

func (m *Manager) lookupAccount(tenantID, accountID string) (auth.Account, error) {
	accounts, err := m.opts.Store.Accounts(tenantID)
	if err != nil {
		return auth.Account{}, err
	}
	for _, a := range accounts {
		if a.ID == accountID {
			return a, nil
		}
	}
	return auth.Account{}, errors.New("no such account")
}

func (m *Manager) PairingStatus(tenantID, accountID string) auth.PairingStatus {
	m.mu.Lock()
	var ac *account
	if e, ok := m.tenants[tenantID]; ok {
		ac = e.accounts[accountID]
	}
	var p *pairing
	paired := false
	if ac != nil {
		p = ac.pairing
		paired = ac.linked()
	}
	m.mu.Unlock()
	if paired {
		return auth.PairingStatus{State: "paired"}
	}
	if p == nil {
		return auth.PairingStatus{State: "idle"}
	}
	return p.get()
}

func (m *Manager) StartPairing(tenantID, accountID, phone string) error {
	t, err := m.lookupActive(tenantID)
	if err != nil {
		return err
	}
	a, err := m.lookupAccount(tenantID, accountID)
	if err != nil {
		return err
	}

	m.mu.Lock()
	ac := m.accountLocked(tenantID, a)
	if ac.linked() {
		m.mu.Unlock()
		return nil
	}
	stale := ac.bridge
	ac.bridge, ac.reader = nil, nil
	staleCancel := ac.cancel
	ac.cancel = nil
	previous := ac.pairing
	ctx, cancel := context.WithTimeout(m.ctx, pairingTimeout)
	p := &pairing{status: auth.PairingStatus{State: "starting"}, cancel: cancel}
	ac.pairing = p
	m.mu.Unlock()

	if staleCancel != nil {
		staleCancel()
	}
	if stale != nil {
		stale.Close()
	}
	if previous != nil {
		previous.stop()
	}

	go m.runPairing(ctx, t, a, p, phone)
	return nil
}

func (m *Manager) lookupActive(id string) (auth.Tenant, error) {
	tenants, err := m.opts.Store.Tenants()
	if err != nil {
		return auth.Tenant{}, err
	}
	for _, t := range tenants {
		if t.ID == id && t.Status == auth.StatusActive {
			return t, nil
		}
	}
	return auth.Tenant{}, errors.New("this sign-in is not active")
}

func (m *Manager) runPairing(ctx context.Context, t auth.Tenant, a auth.Account, p *pairing, phone string) {
	defer p.cancel()
	name := t.Name + "/" + a.Label

	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			return
		}
		m.opts.Logger.Warnf("pairing for %s failed: %v", name, err)
		p.set(func(s *auth.PairingStatus) {
			*s = auth.PairingStatus{State: "failed", Error: friendlyPairingError(err)}
		})
	}

	bridge, err := wabridge.Open(m.accountDir(t.ID, a.ID), m.logger(t.Name, a.Label))
	if err != nil {
		fail(err)
		return
	}
	p.mu.Lock()
	p.bridge = bridge
	p.mu.Unlock()

	_, err = bridge.Connect(ctx, wabridge.PairingOptions{
		Phone: phone,
		Out:   discard{},
		OnQR: func(code string) {
			p.set(func(s *auth.PairingStatus) { *s = auth.PairingStatus{State: "qr", QR: code} })
		},
		OnPairCode: func(code string) {
			p.set(func(s *auth.PairingStatus) { *s = auth.PairingStatus{State: "code", Code: code} })
		},
	})
	if err == nil {
		err = bridge.WaitConnected(30 * time.Second)
	}

	p.mu.Lock()
	owned := p.bridge == bridge
	p.bridge = nil
	p.mu.Unlock()
	if !owned {
		return
	}
	if err != nil {
		bridge.Close()
		fail(err)
		return
	}

	m.mu.Lock()
	var ac *account
	if e, ok := m.tenants[t.ID]; ok {
		ac = e.accounts[a.ID]
	}
	current := ac != nil && ac.pairing == p
	if current {
		ac.pairing = nil
	}
	m.mu.Unlock()
	if !current {
		bridge.Close()
		return
	}
	m.attach(t.ID, a.ID, bridge)
	m.opts.Logger.Infof("Linked WhatsApp for %s", name)
}

func friendlyPairingError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The code expired before it was used."
	default:
		return fmt.Sprintf("WhatsApp refused the link: %v", err)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

type directory struct {
	manager  *Manager
	tenantID string
}

func (d directory) Accounts() ([]mcpserver.AccountInfo, error) {
	statuses, err := d.manager.Accounts(d.tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]mcpserver.AccountInfo, 0, len(statuses))
	for _, s := range statuses {
		out = append(out, mcpserver.AccountInfo{Account: s.Label, Phone: s.Phone, Linked: s.Linked, Connected: s.Connected})
	}
	return out, nil
}

func (d directory) Backend(label string) (mcpserver.Backend, bool) {
	m := d.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[d.tenantID]
	if !ok {
		return mcpserver.Backend{}, false
	}
	for _, ac := range e.accounts {
		if ac.label != label || ac.bridge == nil || ac.reader == nil {
			continue
		}
		return mcpserver.Backend{
			Reader:       ac.reader,
			Sender:       ac.bridge,
			StoreDir:     ac.bridge.Store.Dir(),
			MediaBaseURL: m.opts.MediaBaseURL + "/" + ac.id,
		}, true
	}
	return mcpserver.Backend{}, false
}
