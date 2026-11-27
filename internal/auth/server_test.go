package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type fakePairer struct {
	mu       sync.Mutex
	paired   map[string]bool
	started  []string
	accounts map[string][]AccountStatus
	removed  []string
}

func (f *fakePairer) Accounts(tenantID string) ([]AccountStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]AccountStatus, len(f.accounts[tenantID]))
	copy(out, f.accounts[tenantID])
	for i := range out {
		out[i].Linked = f.paired[tenantID]
	}
	return out, nil
}

func (f *fakePairer) AddAccount(tenantID, label string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	label = NormalizeLabel(label)
	if label == "" {
		return "", ErrBadLabel
	}
	for _, a := range f.accounts[tenantID] {
		if a.Label == label {
			return "", ErrLabelTaken
		}
	}
	id := "acct-" + tenantID + "-" + label
	if f.accounts == nil {
		f.accounts = map[string][]AccountStatus{}
	}
	f.accounts[tenantID] = append(f.accounts[tenantID], AccountStatus{ID: id, Label: label})
	return id, nil
}

func (f *fakePairer) RemoveAccount(tenantID, accountID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.accounts[tenantID][:0]
	found := false
	for _, a := range f.accounts[tenantID] {
		if a.ID == accountID {
			found = true
			continue
		}
		kept = append(kept, a)
	}
	if !found {
		return ErrNotFound
	}
	f.accounts[tenantID] = kept
	f.removed = append(f.removed, accountID)
	return nil
}

func (f *fakePairer) Paired(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paired[id]
}

func (f *fakePairer) StartPairing(id, accountID, phone string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, id+":"+accountID+":"+phone)
	return nil
}

func (f *fakePairer) PairingStatus(id, accountID string) PairingStatus {
	if f.Paired(id) {
		return PairingStatus{State: "paired"}
	}
	return PairingStatus{State: "qr", QR: "2@abc"}
}

type harness struct {
	t      *testing.T
	srv    *httptest.Server
	store  *Store
	pairer *fakePairer
	client *http.Client
	base   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	h := &harness{t: t, store: store, pairer: &fakePairer{paired: map[string]bool{}}}
	mux := http.NewServeMux()
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	h.base = h.srv.URL + "/whatsapp"

	as, err := NewServer(Config{PublicURL: h.base, Store: store, Pairer: h.pairer})
	if err != nil {
		t.Fatal(err)
	}
	as.Register(mux)
	mux.Handle("/whatsapp", as.RequireToken(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "tenant="+TenantFromContext(r.Context()))
	})))

	jar, _ := cookiejar.New(nil)
	h.client = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return h
}

func (h *harness) registerClient(redirect string) string {
	h.t.Helper()
	body := `{"redirect_uris":["` + redirect + `"],"token_endpoint_auth_method":"none","client_name":"Test client"}`
	resp, err := h.client.Post(h.base+"/oauth/register", "application/json", strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("register: %d %s", resp.StatusCode, b)
	}
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return out["client_id"].(string)
}

const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXkdBjftJeZ4CVP"

func challenge() string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

var requestField = regexp.MustCompile(`name="request" value="([^"]+)"`)

func (h *harness) beginAuthorize(clientID, redirect string) string {
	h.t.Helper()
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"code_challenge":        {challenge()},
		"code_challenge_method": {"S256"},
		"state":                 {"xyz"},
		"resource":              {h.base},
	}
	resp, err := h.client.Get(h.base + "/oauth/authorize?" + q.Encode())
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("authorize: %d %s", resp.StatusCode, b)
	}
	m := requestField.FindSubmatch(b)
	if m == nil {
		h.t.Fatalf("no request id in login page: %s", b)
	}
	return string(m[1])
}

func (h *harness) submitKey(reqID, key string) *http.Response {
	h.t.Helper()
	resp, err := h.client.PostForm(h.base+"/oauth/authorize", url.Values{"request": {reqID}, "key": {key}})
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (h *harness) tokenRequest(form url.Values) (int, map[string]any) {
	h.t.Helper()
	resp, err := h.client.PostForm(h.base+"/oauth/token", form)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (h *harness) callMCP(token string) (int, string) {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.base, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func codeFrom(t *testing.T, resp *http.Response, redirect string) string {
	t.Helper()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if !strings.HasPrefix(loc.String(), redirect) {
		t.Fatalf("redirected to %s, want %s", loc, redirect)
	}
	if loc.Query().Get("state") != "xyz" {
		t.Fatalf("state not echoed: %s", loc)
	}
	return loc.Query().Get("code")
}

func TestFullFlowForPairedTenant(t *testing.T) {
	h := newHarness(t)
	tenant, key, err := h.store.AddTenant("alice")
	if err != nil {
		t.Fatal(err)
	}
	h.pairer.paired[tenant.ID] = true

	redirect := "http://localhost:33418/callback"
	clientID := h.registerClient(redirect)
	code := codeFrom(t, h.submitKey(h.beginAuthorize(clientID, redirect), key), redirect)

	status, tok := h.tokenRequest(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"redirect_uri":  {redirect},
		"code_verifier": {verifier},
	})
	if status != http.StatusOK {
		t.Fatalf("token: %d %v", status, tok)
	}
	access := tok["access_token"].(string)

	if status, body := h.callMCP(access); status != http.StatusOK || body != "tenant="+tenant.ID {
		t.Fatalf("mcp call: %d %q", status, body)
	}

	if status, _ := h.tokenRequest(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "code_verifier": {verifier}}); status != http.StatusBadRequest {
		t.Fatalf("code reuse allowed: %d", status)
	}

	refresh := tok["refresh_token"].(string)
	status, tok2 := h.tokenRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}})
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, tok2)
	}
	if status, _ := h.tokenRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}}); status != http.StatusBadRequest {
		t.Fatalf("refresh token reuse allowed: %d", status)
	}

	if err := h.store.SetStatus("alice", StatusDisabled); err != nil {
		t.Fatal(err)
	}
	if status, _ := h.callMCP(tok2["access_token"].(string)); status != http.StatusUnauthorized {
		t.Fatalf("disabled tenant still authorised: %d", status)
	}
}

func TestMCPRequiresToken(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequest(http.MethodPost, h.base, nil)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource/whatsapp") {
		t.Fatalf("WWW-Authenticate: %q", resp.Header.Get("WWW-Authenticate"))
	}
	if status, _ := h.callMCP("wat_forged"); status != http.StatusUnauthorized {
		t.Fatalf("forged token accepted: %d", status)
	}
}

func TestWrongKeyAndBadVerifier(t *testing.T) {
	h := newHarness(t)
	tenant, key, _ := h.store.AddTenant("bob")
	h.pairer.paired[tenant.ID] = true
	redirect := "https://claude.ai/api/mcp/auth_callback"
	clientID := h.registerClient(redirect)

	reqID := h.beginAuthorize(clientID, redirect)
	if resp := h.submitKey(reqID, "wak_wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d", resp.StatusCode)
	}
	code := codeFrom(t, h.submitKey(reqID, key), redirect)
	status, _ := h.tokenRequest(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"code_verifier": {strings.Repeat("x", 50)},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("bad verifier accepted: %d", status)
	}
}

func TestAuthorizeRejectsUnregisteredRedirect(t *testing.T) {
	h := newHarness(t)
	clientID := h.registerClient("https://claude.ai/api/mcp/auth_callback")
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {"https://evil.example/cb"},
		"code_challenge":        {challenge()},
		"code_challenge_method": {"S256"},
	}
	resp, err := h.client.Get(h.base + "/oauth/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestRegisterRejectsRemoteHTTPRedirect(t *testing.T) {
	h := newHarness(t)
	resp, err := h.client.Post(h.base+"/oauth/register", "application/json",
		strings.NewReader(`{"redirect_uris":["http://evil.example/cb"]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestUnpairedTenantIsSentToPairingThenContinues(t *testing.T) {
	h := newHarness(t)
	tenant, key, _ := h.store.AddTenant("carol")
	redirect := "http://127.0.0.1:9999/cb"
	clientID := h.registerClient(redirect)

	resp := h.submitKey(h.beginAuthorize(clientID, redirect), key)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/whatsapp/pair" {
		t.Fatalf("expected redirect to pairing, got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	added := h.postForm("/pair/accounts", url.Values{"label": {"Personal"}})
	accountID := "acct-" + tenant.ID + "-personal"
	if added.StatusCode != http.StatusSeeOther || added.Header.Get("Location") != "/whatsapp/pair/link?account="+accountID {
		t.Fatalf("expected redirect to the link page, got %d %s", added.StatusCode, added.Header.Get("Location"))
	}

	statusResp, err := h.client.Get(h.base + "/pair/status?account=" + accountID)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]string
	json.NewDecoder(statusResp.Body).Decode(&st)
	statusResp.Body.Close()
	if st["state"] != "qr" || !strings.HasPrefix(st["qr"], "data:image/png;base64,") {
		t.Fatalf("status: %v", st)
	}

	h.pairer.mu.Lock()
	h.pairer.paired[tenant.ID] = true
	h.pairer.mu.Unlock()

	cont, err := h.client.Get(h.base + "/pair/continue")
	if err != nil {
		t.Fatal(err)
	}
	cont.Body.Close()
	if code := codeFrom(t, cont, redirect); code == "" {
		t.Fatal("no code after pairing")
	}
}

func TestPairStatusNeedsSession(t *testing.T) {
	h := newHarness(t)
	resp, err := h.client.Get(h.base + "/pair/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestMetadataEndpoints(t *testing.T) {
	h := newHarness(t)
	for _, path := range []string{
		"/.well-known/oauth-authorization-server/whatsapp",
		"/.well-known/oauth-protected-resource/whatsapp",
		"/whatsapp/.well-known/oauth-authorization-server",
	} {
		resp, err := h.client.Get(h.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		if out["issuer"] != nil && out["issuer"] != h.base {
			t.Fatalf("%s issuer %v", path, out["issuer"])
		}
		if out["resource"] != nil && out["resource"] != h.base {
			t.Fatalf("%s resource %v", path, out["resource"])
		}
	}
}

func TestRotateKeyRevokesTokens(t *testing.T) {
	h := newHarness(t)
	tenant, oldKey, _ := h.store.AddTenant("dave")
	if err := h.store.SaveToken("wat_x", "access", tenant.ID, "c", timeNowPlusHour()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.RotateKey("dave"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.LookupToken("wat_x", "access"); err == nil {
		t.Fatal("token survived key rotation")
	}
	if _, err := h.store.TenantByKey(oldKey); err == nil {
		t.Fatal("old key still valid")
	}
}

func TestAPITokenAuthorisesAndIsRevokedByRotation(t *testing.T) {
	h := newHarness(t)
	tenant, _, _ := h.store.AddTenant("erin")
	imported := strings.Repeat("ab", 32)
	if _, err := h.store.AddAPIToken("erin", imported); err != nil {
		t.Fatal(err)
	}
	if status, body := h.callMCP(imported); status != http.StatusOK || body != "tenant="+tenant.ID {
		t.Fatalf("api token: %d %q", status, body)
	}
	if status, _ := h.tokenRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {imported}, "client_id": {"x"}}); status == http.StatusOK {
		t.Fatal("api token accepted as a refresh token")
	}
	if _, err := h.store.AddAPIToken("erin", "short"); err == nil {
		t.Fatal("short token accepted")
	}
	if _, err := h.store.RotateKey("erin"); err != nil {
		t.Fatal(err)
	}
	if status, _ := h.callMCP(imported); status != http.StatusUnauthorized {
		t.Fatalf("api token survived rotation: %d", status)
	}
}

func TestPairLoginFromBrowserWithNullOrigin(t *testing.T) {
	h := newHarness(t)
	_, key, _ := h.store.AddTenant("fay")
	post := func(origin, site string) int {
		req, _ := http.NewRequest(http.MethodPost, h.base+"/pair", strings.NewReader(url.Values{"key": {key}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("null", "same-origin"); code != http.StatusSeeOther {
		t.Fatalf("same-origin form post with null Origin: %d", code)
	}
	if code := post("https://evil.example", "cross-site"); code != http.StatusBadRequest {
		t.Fatalf("cross-site post accepted: %d", code)
	}
	if code := post("https://evil.example", ""); code != http.StatusBadRequest {
		t.Fatalf("foreign Origin accepted: %d", code)
	}
}

func (h *harness) postForm(path string, form url.Values) *http.Response {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (h *harness) pageBody(path string) (int, string) {
	h.t.Helper()
	resp, err := h.client.Get(h.base + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (h *harness) signInToPairPage(key string) {
	h.t.Helper()
	resp := h.postForm("/pair", url.Values{"key": {key}})
	if resp.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("pair sign-in status %d", resp.StatusCode)
	}
}

func TestAccountsPageAddsListsAndRemovesAccounts(t *testing.T) {
	h := newHarness(t)
	tenant, key, _ := h.store.AddTenant("erin")
	h.signInToPairPage(key)

	for _, label := range []string{"personal", "work"} {
		if resp := h.postForm("/pair/accounts", url.Values{"label": {label}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("add %s: status %d", label, resp.StatusCode)
		}
	}
	status, body := h.pageBody("/pair")
	if status != http.StatusOK || !strings.Contains(body, ">personal<") || !strings.Contains(body, ">work<") {
		t.Fatalf("accounts page (%d) does not list both labels: %s", status, body)
	}

	duplicate := h.postForm("/pair/accounts", url.Values{"label": {"work"}})
	if duplicate.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate label: status %d", duplicate.StatusCode)
	}

	workID := "acct-" + tenant.ID + "-work"
	if resp := h.postForm("/pair/accounts/remove", url.Values{"account": {workID}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: status %d", resp.StatusCode)
	}
	if len(h.pairer.removed) != 1 || h.pairer.removed[0] != workID {
		t.Fatalf("removed %v", h.pairer.removed)
	}
}

func TestPairingRefusesAnotherTenantsAccount(t *testing.T) {
	h := newHarness(t)
	owner, _, _ := h.store.AddTenant("frank")
	_, intruderKey, _ := h.store.AddTenant("grace")
	foreignID, _ := h.pairer.AddAccount(owner.ID, "personal")
	h.signInToPairPage(intruderKey)

	resp, err := h.client.Get(h.base + "/pair/status?account=" + foreignID)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status for a foreign account: %d", resp.StatusCode)
	}
	if start := h.postForm("/pair/start", url.Values{"account": {foreignID}}); start.StatusCode != http.StatusNotFound {
		t.Fatalf("start for a foreign account: %d", start.StatusCode)
	}
	if remove := h.postForm("/pair/accounts/remove", url.Values{"account": {foreignID}}); remove.StatusCode != http.StatusBadRequest {
		t.Fatalf("remove for a foreign account: %d", remove.StatusCode)
	}
	if len(h.pairer.started) != 0 || len(h.pairer.removed) != 0 {
		t.Fatalf("pairer was reached: started %v removed %v", h.pairer.started, h.pairer.removed)
	}
}

func TestAccountsPageNeedsSession(t *testing.T) {
	h := newHarness(t)
	if resp := h.postForm("/pair/accounts", url.Values{"label": {"personal"}}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/whatsapp/pair" {
		t.Fatalf("add without a session: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if len(h.pairer.accounts) != 0 {
		t.Fatal("an account was added without a session")
	}
}
