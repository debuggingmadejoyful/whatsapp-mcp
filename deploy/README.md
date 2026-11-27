# Deploying to mcp.hjoel.com/whatsapp

Same k3s cluster as xpm-mcp: Traefik ingress, cert-manager `letsencrypt-production`, local-path
storage. Kubeconfig is `~/.kube/config_npo`.

```bash
export KUBECONFIG=~/.kube/config_npo
```

## How access works

The server is multi-tenant. Each person who signs in is a tenant, and a tenant can link several
WhatsApp accounts. Every account has its own session, message store and media under
`/data/tenants/<id>/accounts/<account>/`. Nobody can sign in without an access
key, and only an admin with `kubectl exec` can create one.

`PUBLIC_URL=https://mcp.hjoel.com/whatsapp` turns this mode on. The binary is then its own OAuth 2.1
authorization server: MCP clients discover it from the `401` on `/whatsapp`, register themselves
(dynamic client registration), and send the user's browser to a sign-in page that asks for the
access key. PKCE with S256 is required. Access tokens last an hour and refresh tokens 60 days, and
refresh tokens rotate on every use. Tokens, clients and tenants live in `/data/auth.db`, hashed.

If the tenant has no linked WhatsApp yet, sign-in continues to the accounts page. The tenant gives
the account a label, links it with a QR code or an 8-digit code for a phone number, and the OAuth
redirect finishes once the device is linked. The same page is at
`https://mcp.hjoel.com/whatsapp/pair` for adding another account, re-linking one after WhatsApp
drops the device, and removing one. A tenant can hold up to 8 accounts.

Tools take the label as their `account` argument and `list_accounts` returns the labels. A read tool
may leave `account` out while exactly one account is linked, and the send tools always need it. With
no linked account every tool fails with a message that points at the accounts page. A client that is
already connected sees a newly linked account on its next call, without reconnecting.

`download_media` returns a `url` under `/whatsapp/media/<account id>/<chat>/<file>`, served from the
caller's own tenant directory behind the same bearer token.

Traefik routes `/whatsapp` and the three `/.well-known/*/whatsapp` discovery paths to this service.
Everything else on the host stays with xpm-mcp. Writes stay off (`ALLOW_WRITES=false`) for every
tenant.

## Once, per cluster

```bash
kubectl apply -f deploy/namespace.yaml

kubectl get secret registry-credentials -n xpm-mcp -o yaml \
  | sed -e 's/namespace: xpm-mcp/namespace: whatsapp-mcp/' -e '/resourceVersion:/d' -e '/uid:/d' -e '/creationTimestamp:/d' \
  | kubectl apply -n whatsapp-mcp -f -

kubectl apply -f deploy/pvc.yaml
```

## Each release

```bash
SHA=$(git rev-parse --short HEAD)
docker build -t ghcr.io/dovijoel/whatsapp-mcp:$SHA .
docker push ghcr.io/dovijoel/whatsapp-mcp:$SHA

sed "s|PLACEHOLDER|$SHA|" deploy/deployment.yaml | kubectl apply -f -
kubectl apply -f deploy/service.yaml -f deploy/ingress.yaml
kubectl rollout status deploy/whatsapp-mcp -n whatsapp-mcp
```

## Managing tenants

```bash
wa() { kubectl -n whatsapp-mcp exec deploy/whatsapp-mcp -c whatsapp-mcp -- whatsapp-mcp tenant "$@"; }

wa add dani            # prints the access key once
wa list
wa add-token dani      # long-lived bearer token for clients without OAuth
wa rotate-key dani     # new key, every client and API token signed out
wa disable dani        # sign-in refused, WhatsApp disconnected, data kept
wa enable dani
wa remove dani         # unlinks every device from the phone and deletes the data
wa accounts dani       # the WhatsApp accounts dani has added
wa remove-account dani work
```

The running server picks up `disable`, `enable`, `remove` and new tenants within 30 seconds.

## Moving to several accounts per tenant

Releases before this one kept a tenant's single session directly in `/data/tenants/<id>/`. On its
first pass the new server moves that session, its messages and its media into an account labelled
`main`, so existing links carry over without a new scan. `wa list` shows `+1 awaiting migration`
until that has happened. The move is a rename inside the volume and is not undone by rolling the
image back, so take a copy of `/data` first:

```bash
kubectl -n whatsapp-mcp scale deploy/whatsapp-mcp --replicas=0
kubectl -n whatsapp-mcp run backup --rm -it --restart=Never --image=busybox \
  --overrides='{"spec":{"containers":[{"name":"backup","image":"busybox","command":["tar","czf","/data/backup-before-accounts.tgz","-C","/data","auth.db","tenants"],"volumeMounts":[{"name":"d","mountPath":"/data"}]}],"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"whatsapp-mcp-data"}}]}}'
```

Media URLs gained an account segment, so a `url` handed out by the previous release stops working.

## Moving from the single-user deployment

The first multi-tenant release leaves the old session at the top of `/data` untouched and unused.
Adopt it into a tenant so the existing link and message history carry over without a new scan:

```bash
wa add dovi -adopt
```

That moves `whatsapp.db*`, `messages.db*` and the media folders into the new tenant directory, and
the server connects it on its next pass.

Clients that send a fixed `Authorization` header, such as the Grok bot, keep working if the old
bearer token is imported as that tenant's API token:

```bash
source ~/.config/secrets/whatsapp-mcp.env
wa add-token dovi -value "$WHATSAPP_MCP_TOKEN"
```

`wa add-token <name>` without `-value` issues a fresh one. `rotate-key` revokes API tokens too. The
old `whatsapp-mcp-proxy` Secret is no longer used:

```bash
kubectl -n whatsapp-mcp delete secret whatsapp-mcp-proxy
```

## Connecting a client

Claude Code:

```bash
claude mcp add --transport http whatsapp https://mcp.hjoel.com/whatsapp
```

claude.ai: Settings, Connectors, Add custom connector, URL `https://mcp.hjoel.com/whatsapp`.

Either opens a browser for the access key, and for pairing if the tenant has none yet.

## Checking

```bash
curl -si https://mcp.hjoel.com/whatsapp -X POST | grep -i -e '^HTTP' -e www-authenticate   # 401 with resource_metadata
curl -s https://mcp.hjoel.com/.well-known/oauth-authorization-server/whatsapp | head -c 200
kubectl -n whatsapp-mcp exec deploy/whatsapp-mcp -- wget -qO- http://127.0.0.1:8080/healthz  # ok <connected>/<tenants>
curl -s https://mcp.hjoel.com/healthz                                                        # xpm-mcp, untouched
```
