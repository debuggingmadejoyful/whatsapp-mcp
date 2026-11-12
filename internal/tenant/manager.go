package tenant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	id      string
	name    string
	bridge  *wabridge.Bridge
	server  *mcp.Server
	cancel  context.CancelFunc
	pairing *pairing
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

type Manager struct {
	opts    Options
	ctx     context.Context
	mu      sync.Mutex
	tenants map[string]*entry
}

func NewManager(ctx context.Context, opts Options) *Manager {
	return &Manager{opts: opts, ctx: ctx, tenants: map[string]*entry{}}
}

func Dir(root, tenantID string) string {
	return filepath.Join(root, "tenants", tenantID)
}

func (m *Manager) dir(id string) string { return Dir(m.opts.Root, id) }

func (m *Manager) logger(name string) waLog.Logger {
	return m.opts.Logger.Sub(name)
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
			m.ensure(t)
		case auth.StatusDisabled:
			m.detach(t.ID, false)
		case auth.StatusRemoved:
			m.remove(t)
		}
	}
}

func (m *Manager) ensure(t auth.Tenant) {
	m.mu.Lock()
	e, ok := m.tenants[t.ID]
	if !ok {
		e = &entry{id: t.ID, name: t.Name}
		m.tenants[t.ID] = e
	}
	needsConnect := e.bridge == nil && e.pairing == nil
	m.mu.Unlock()

	if !needsConnect || !hasSession(m.dir(t.ID)) {
		return
	}
	bridge, err := wabridge.Open(m.dir(t.ID), m.logger(t.Name))
	if err != nil {
		m.opts.Logger.Errorf("open bridge for %s: %v", t.Name, err)
		return
	}
	if bridge.Client.Store.ID == nil {
		bridge.Close()
		return
	}
	if _, err := bridge.Connect(m.ctx, wabridge.PairingOptions{}); err != nil {
		m.opts.Logger.Errorf("connect %s: %v", t.Name, err)
		bridge.Close()
		return
	}
	m.attach(t.ID, bridge)
}

func hasSession(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "whatsapp.db"))
	return err == nil
}

func (m *Manager) attach(id string, bridge *wabridge.Bridge) {
	ctx, cancel := context.WithCancel(m.ctx)
	server := mcpserver.New(tools.NewReader(bridge.Store.DB()), bridge, mcpserver.Options{
		AllowWrites:  m.opts.AllowWrites,
		StoreDir:     bridge.Store.Dir(),
		MediaBaseURL: m.opts.MediaBaseURL,
	})

	m.mu.Lock()
	e, ok := m.tenants[id]
	if !ok || e.bridge != nil {
		m.mu.Unlock()
		cancel()
		bridge.Close()
		return
	}
	e.bridge = bridge
	e.server = server
	e.cancel = cancel
	name := e.name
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
			m.detach(id, false)
		}
	}()
}

func (m *Manager) detach(id string, logout bool) {
	m.mu.Lock()
	e, ok := m.tenants[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	bridge, cancel, p := e.bridge, e.cancel, e.pairing
	e.bridge, e.server, e.cancel, e.pairing = nil, nil, nil, nil
	m.mu.Unlock()

	if p != nil {
		p.cancel()
	}
	if cancel != nil {
		cancel()
	}
	if bridge != nil {
		if logout && bridge.Client.IsLoggedIn() {
			ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
			if err := bridge.Client.Logout(ctx); err != nil {
				m.opts.Logger.Warnf("logout %s: %v", e.name, err)
			}
			done()
		}
		bridge.Close()
	}
}

func (m *Manager) remove(t auth.Tenant) {
	m.detach(t.ID, true)
	m.mu.Lock()
	delete(m.tenants, t.ID)
	m.mu.Unlock()
	if err := os.RemoveAll(m.dir(t.ID)); err != nil {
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
		m.detach(id, false)
	}
}

func (m *Manager) Server(id string) *mcp.Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.tenants[id]; ok && e.server != nil {
		return e.server
	}
	return unlinkedServer(m.opts.PairURL)
}

func (m *Manager) StoreDir(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[id]
	if !ok || e.bridge == nil {
		return "", false
	}
	return e.bridge.Store.Dir(), true
}

func (m *Manager) Connected() (connected, total int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.tenants {
		total++
		if e.bridge != nil && e.bridge.Client.IsConnected() {
			connected++
		}
	}
	return connected, total
}

func (m *Manager) Paired(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tenants[id]
	return ok && e.bridge != nil && e.bridge.Client.Store.ID != nil
}

func (m *Manager) PairingStatus(id string) auth.PairingStatus {
	m.mu.Lock()
	e, ok := m.tenants[id]
	var p *pairing
	paired := false
	if ok {
		p = e.pairing
		paired = e.bridge != nil && e.bridge.Client.Store.ID != nil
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

func (m *Manager) StartPairing(id, phone string) error {
	t, err := m.lookupActive(id)
	if err != nil {
		return err
	}

	m.mu.Lock()
	e, ok := m.tenants[id]
	if !ok {
		e = &entry{id: id, name: t.Name}
		m.tenants[id] = e
	}
	if e.bridge != nil && e.bridge.Client.Store.ID != nil {
		m.mu.Unlock()
		return nil
	}
	previous := e.pairing
	ctx, cancel := context.WithTimeout(m.ctx, pairingTimeout)
	p := &pairing{status: auth.PairingStatus{State: "starting"}, cancel: cancel}
	e.pairing = p
	m.mu.Unlock()

	if previous != nil {
		previous.cancel()
		previous.mu.Lock()
		old := previous.bridge
		previous.mu.Unlock()
		if old != nil {
			old.Close()
		}
	}

	go m.runPairing(ctx, t, p, phone)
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
	return auth.Tenant{}, errors.New("this account is not active")
}

func (m *Manager) runPairing(ctx context.Context, t auth.Tenant, p *pairing, phone string) {
	defer p.cancel()

	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			return
		}
		m.opts.Logger.Warnf("pairing for %s failed: %v", t.Name, err)
		p.set(func(s *auth.PairingStatus) {
			*s = auth.PairingStatus{State: "failed", Error: friendlyPairingError(err)}
		})
	}

	bridge, err := wabridge.Open(m.dir(t.ID), m.logger(t.Name))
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
	if err != nil {
		bridge.Close()
		fail(err)
		return
	}

	m.mu.Lock()
	e, ok := m.tenants[t.ID]
	current := ok && e.pairing == p
	if current {
		e.pairing = nil
	}
	m.mu.Unlock()
	if !current {
		bridge.Close()
		return
	}
	m.attach(t.ID, bridge)
	m.opts.Logger.Infof("Linked WhatsApp for %s", t.Name)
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
