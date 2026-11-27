package auth

import (
	"html/template"
	"net/http"
)

type loginView struct {
	Action     string
	Request    string
	ClientName string
	Error      string
}

type pairView struct {
	Script  string
	Base    string
	Account string
	Label   string
}

type accountsView struct {
	Base     string
	Accounts []AccountStatus
	Error    string
	Continue string
	CanAdd   bool
}

const pageStyle = `
:root { color-scheme: light dark; --bg: #f6f7f6; --card: #fff; --fg: #1b1f1d; --muted: #5d6662; --accent: #1f7a4d; --err: #b3261e; --line: #d9dedb; }
@media (prefers-color-scheme: dark) { :root { --bg: #111413; --card: #1a1e1c; --fg: #e6ebe8; --muted: #9aa49f; --accent: #4cc38a; --err: #f2b8b5; --line: #2c3330; } }
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--fg); font: 16px/1.5 system-ui, sans-serif; display: flex; min-height: 100vh; align-items: center; justify-content: center; padding: 16px; }
main { background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 28px; width: 100%; max-width: 420px; }
h1 { font-size: 1.25rem; margin: 0 0 8px; }
p { color: var(--muted); margin: 0 0 16px; }
label { display: block; font-weight: 600; margin-bottom: 6px; }
input { width: 100%; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; background: transparent; color: inherit; font: inherit; }
button { margin-top: 12px; width: 100%; padding: 10px 12px; border: 0; border-radius: 8px; background: var(--accent); color: #fff; font: inherit; font-weight: 600; cursor: pointer; }
button.secondary { background: transparent; color: var(--accent); border: 1px solid var(--line); }
button.danger { background: var(--err); color: var(--card); }
a { color: var(--accent); }
a.button { display: block; margin-top: 12px; padding: 10px 12px; border-radius: 8px; background: var(--accent); color: #fff; font-weight: 600; text-align: center; text-decoration: none; }
.account { border: 1px solid var(--line); border-radius: 8px; padding: 12px 14px; margin-bottom: 12px; }
.account .name { font-weight: 600; }
.account .state { color: var(--muted); }
.account details { margin-top: 8px; }
.account summary { color: var(--muted); cursor: pointer; }
.back { display: block; margin-top: 20px; text-align: center; }
.error { color: var(--err); }
.qr { display: block; margin: 0 auto 16px; width: 100%; max-width: 264px; image-rendering: pixelated; background: #fff; padding: 8px; border-radius: 8px; }
.code { font: 600 2rem/1.2 ui-monospace, monospace; letter-spacing: 0.15em; text-align: center; margin: 8px 0 16px; }
.hidden { display: none; }
hr { border: 0; border-top: 1px solid var(--line); margin: 20px 0; }
`

var loginTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>WhatsApp MCP sign-in</title><style>` + pageStyle + `</style></head>
<body><main>
<h1>Sign in to WhatsApp MCP</h1>
{{if .ClientName}}<p>{{.ClientName}} is asking to read your WhatsApp messages.</p>{{else}}<p>Enter the access key you were given.</p>{{end}}
{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
<form method="post" action="{{.Action}}">
{{if .Request}}<input type="hidden" name="request" value="{{.Request}}">{{end}}
<label for="key">Access key</label>
<input id="key" name="key" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Continue</button>
</form>
</main></body></html>`))

var pairTmpl = template.Must(template.New("pair").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Link WhatsApp</title><style>` + pageStyle + `</style></head>
<body><main data-base="{{.Base}}" data-account="{{.Account}}">
<h1>Link WhatsApp account {{.Label}}</h1>
<p id="message">Connecting to WhatsApp…</p>
<img id="qr" class="qr hidden" alt="WhatsApp pairing QR code">
<div id="code" class="code hidden"></div>
<p id="error" class="error hidden"></p>
<button id="continue" class="hidden" type="button">Continue</button>
<div id="options" class="hidden">
<button id="retry" type="button">Show a QR code</button>
<hr>
<form id="phone-form">
<label for="phone">Or link with your phone number</label>
<input id="phone" name="phone" type="tel" inputmode="tel" placeholder="27821234567" autocomplete="tel">
<button class="secondary" type="submit">Get a pairing code</button>
</form>
</div>
<a class="back" href="{{.Base}}/pair">Back to accounts</a>
</main><script src="{{.Script}}"></script></body></html>`))

var accountsTmpl = template.Must(template.New("accounts").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>WhatsApp accounts</title><style>` + pageStyle + `</style></head>
<body><main>
<h1>WhatsApp accounts</h1>
{{if .Accounts}}<p>Each account has a label, which is how your assistant tells them apart.</p>{{else}}<p>No WhatsApp account is linked yet. Give the first one a label, such as personal or work.</p>{{end}}
{{if .Error}}<p class="error">{{.Error}}</p>{{end}}
{{range .Accounts}}<div class="account">
<span class="name">{{.Label}}</span>
<span class="state">{{if .Linked}}linked{{if .Phone}} to +{{.Phone}}{{end}}{{else}}not linked{{end}}</span>
{{if not .Linked}}<a class="button" href="{{$.Base}}/pair/link?account={{.ID}}">Link</a>{{end}}
<details><summary>Remove</summary>
<form method="post" action="{{$.Base}}/pair/accounts/remove">
<input type="hidden" name="account" value="{{.ID}}">
<p>This unlinks the device from the phone and deletes the messages stored here for {{.Label}}.</p>
<button class="danger" type="submit">Remove {{.Label}}</button>
</form></details>
</div>{{end}}
{{if .Continue}}<a class="button" href="{{.Continue}}">Continue to your app</a><hr>{{end}}
{{if .CanAdd}}<form method="post" action="{{.Base}}/pair/accounts">
<label for="label">Add an account</label>
<input id="label" name="label" type="text" placeholder="personal" pattern="[A-Za-z0-9][A-Za-z0-9-]{0,31}" maxlength="32" autocapitalize="none" autocomplete="off" required>
<button class="secondary" type="submit">Add and link</button>
</form>{{end}}
</main></body></html>`))

var errorTmpl = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>WhatsApp MCP</title><style>` + pageStyle + `</style></head>
<body><main><h1>Something went wrong</h1><p class="error">{{.}}</p></main></body></html>`))

const pairJS = `(function () {
  var base = document.querySelector("main").dataset.base;
  var account = encodeURIComponent(document.querySelector("main").dataset.account);
  var el = function (id) { return document.getElementById(id); };
  var show = function (id, on) { el(id).classList.toggle("hidden", !on); };
  var started = false;
  var messages = {
    idle: "Choose how to link this WhatsApp account.",
    starting: "Connecting to WhatsApp…",
    qr: "Open WhatsApp on your phone, go to Settings, Linked devices, Link a device, and scan this code.",
    code: "Open WhatsApp on your phone, go to Settings, Linked devices, Link a device, choose Link with phone number instead, and enter this code.",
    paired: "WhatsApp is linked.",
    failed: "Linking did not complete. Try again."
  };

  function render(s) {
    el("message").textContent = messages[s.state] || s.state;
    show("qr", s.state === "qr" && !!s.qr);
    if (s.qr) { el("qr").src = s.qr; }
    show("code", s.state === "code" && !!s.code);
    el("code").textContent = s.code || "";
    show("error", !!s.error);
    el("error").textContent = s.error || "";
    show("options", s.state === "idle" || s.state === "failed" || s.state === "qr");
    el("retry").classList.toggle("hidden", s.state === "qr");
    show("continue", s.state === "paired" && !!s.continue);
    if (s.state === "paired" && s.continue) { window.location.assign(s.continue); }
  }

  function request(method, path, body) {
    return fetch(base + path, {
      method: method,
      credentials: "same-origin",
      headers: body ? { "Content-Type": "application/x-www-form-urlencoded" } : {},
      body: body
    }).then(function (r) {
      if (r.status === 401) { window.location.reload(); throw new Error("signed out"); }
      return r.json();
    });
  }

  function start(phone) {
    started = true;
    return request("POST", "/pair/start", "account=" + account + "&phone=" + encodeURIComponent(phone || "")).then(render);
  }

  function poll() {
    request("GET", "/pair/status?account=" + account).then(function (s) {
      if (s.state === "idle" && !started) { return start(""); }
      render(s);
    }).catch(function () {}).then(function () { setTimeout(poll, 2000); });
  }

  el("retry").addEventListener("click", function () { start(""); });
  el("continue").addEventListener("click", function () { request("GET", "/pair/status?account=" + account).then(render); });
  el("phone-form").addEventListener("submit", function (e) {
    e.preventDefault();
    start(el("phone").value);
  });
  poll();
})();
`

func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
}

func renderLogin(w http.ResponseWriter, status int, v loginView) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = loginTmpl.Execute(w, v)
}

func renderPair(w http.ResponseWriter, v pairView) {
	pageHeaders(w)
	_ = pairTmpl.Execute(w, v)
}

func renderAccounts(w http.ResponseWriter, status int, v accountsView) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = accountsTmpl.Execute(w, v)
}

func renderError(w http.ResponseWriter, status int, msg string) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = errorTmpl.Execute(w, msg)
}
