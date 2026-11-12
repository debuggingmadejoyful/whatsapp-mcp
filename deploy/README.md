# Deploying to mcp.hjoel.com/whatsapp

Same k3s cluster as xpm-mcp: Traefik ingress, cert-manager `letsencrypt-production`, local-path
storage. Kubeconfig is `~/.kube/config_npo`.

```bash
export KUBECONFIG=~/.kube/config_npo
```

The pod runs two containers. `whatsapp-mcp` listens on pod loopback only. `proxy` is an
unprivileged nginx that accepts `/whatsapp` on 8080, requires `Authorization: Bearer <token>`, and
forwards to `127.0.0.1:8765/mcp`. Traefik routes `mcp.hjoel.com/whatsapp` to that proxy and leaves
every other path on the host to xpm-mcp.

nginx also serves the store directory read-only at `/whatsapp/media/<chat>/<file>` behind the same
token, and only two path segments deep, so the SQLite databases at the top of `/data` are never
reachable. `MEDIA_BASE_URL` on the `whatsapp-mcp` container points at that prefix, which makes
`download_media` add a `url` to its result that a remote agent can fetch with the bearer header.

The token lives in `~/.config/secrets/whatsapp-mcp.env` and is baked into the nginx config stored in
the `whatsapp-mcp-proxy` Secret. Writes stay off (`ALLOW_WRITES=false`), so the ten read tools are
all a holder of the token can reach.

## Once, per cluster

```bash
kubectl apply -f deploy/namespace.yaml

kubectl get secret registry-credentials -n xpm-mcp -o yaml \
  | sed -e 's/namespace: xpm-mcp/namespace: whatsapp-mcp/' -e '/resourceVersion:/d' -e '/uid:/d' -e '/creationTimestamp:/d' \
  | kubectl apply -n whatsapp-mcp -f -

TOKEN=$(openssl rand -hex 32)
printf 'WHATSAPP_MCP_URL=https://mcp.hjoel.com/whatsapp\nWHATSAPP_MCP_TOKEN=%s\n' "$TOKEN" > ~/.config/secrets/whatsapp-mcp.env
sed "s|__TOKEN__|$TOKEN|" deploy/nginx.conf.template > /tmp/default.conf
kubectl -n whatsapp-mcp create secret generic whatsapp-mcp-proxy --from-file=default.conf=/tmp/default.conf
rm /tmp/default.conf

kubectl apply -f deploy/pvc.yaml
```

Rotating the token is the same three lines with `--dry-run=client -o yaml | kubectl apply -f -` on
the secret, followed by `kubectl rollout restart deploy/whatsapp-mcp -n whatsapp-mcp`.

## Each release

```bash
SHA=$(git rev-parse --short HEAD)
docker build -t ghcr.io/dovijoel/whatsapp-mcp:$SHA .
docker push ghcr.io/dovijoel/whatsapp-mcp:$SHA

sed "s|PLACEHOLDER|$SHA|" deploy/deployment.yaml | kubectl apply -f -
kubectl apply -f deploy/service.yaml -f deploy/ingress.yaml
kubectl rollout status deploy/whatsapp-mcp -n whatsapp-mcp
```

## Pairing

The first start, and any start after WhatsApp drops the linked device, prints a QR code to the
container log and exits if nobody scans it within about 160 seconds. Kubernetes restarts the pod
with growing backoff, so force a fresh code when you are ready to scan:

```bash
kubectl -n whatsapp-mcp delete pod -l app=whatsapp-mcp
kubectl -n whatsapp-mcp logs -f deploy/whatsapp-mcp -c whatsapp-mcp
```

Scan it from WhatsApp > Linked devices > Link a device. To pair with an 8-digit code instead, set
`WA_PAIR_PHONE` to the phone number in international format on the `whatsapp-mcp` container.

The session and message store sit on the `whatsapp-mcp-data` volume. Deleting it means pairing again.

## Checking

```bash
curl -si https://mcp.hjoel.com/whatsapp | head -1                      # 401
curl -si -H "Authorization: Bearer $TOKEN" https://mcp.hjoel.com/whatsapp | head -1   # 405 or 400 from the MCP handler once paired, 502 before
curl -s https://mcp.hjoel.com/healthz                                   # xpm-mcp, untouched
```

Client config for Claude Code:

```bash
claude mcp add --transport http whatsapp https://mcp.hjoel.com/whatsapp --header "Authorization: Bearer $TOKEN"
```
