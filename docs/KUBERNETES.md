# Single-account Kubernetes deployment

Use a **dedicated namespace** in a trusted single-node cluster (Kubernetes 1.29+,
Helm 3.14+ or 4, kubectl and Docker). The chart uses stable service names to
preserve saved callbacks. Do not install another release in the namespace. The
Telegram archive is shared on one node: writable by Telegram, read-only to
Bifrost. Five retained ReadWriteOnce claims require a default provisioner or
`--set storageClass=...`. Set sizes in a private values file before installation.
The class must support POSIX ownership; local-path size requests are not quotas.

All services are ClusterIP. Use a trusted network: provider traffic is HTTP,
Redis is internal and the ingress NetworkPolicy requires an enforcing CNI.
Do not expose these services to the internet or untrusted tenants. Restrict
Secret and pod access and enable encryption at rest. No host ports, external
Ingress, load balancer, privileged pod or Kubernetes API token are required.

The local Telegram API delivers callbacks directly to the bridge. No public
DNS, certificates or tunnel are necessary. The chart sets `TELEGRAM_CALLBACK_URL`
to `http://bifrost.<namespace>.svc.<clusterDomain>:3210` (`cluster.local` by
default). This changes the saved webhook URL on transfer so the local API does
not reuse the old host's cached IP. Leave the OpenWA callback at `http://bifrost:3210`
to retain its subscription. Outside Helm the Telegram URL defaults to
`BRIDGE_CALLBACK_URL`. The Service remains allocated even with no bridge pods.

For a transfer from another cluster with the **same** DNS names, add
`--set-string telegramCallbackSuffix=move-2` to `helm install`, choosing a fresh
DNS label of at most 55 characters. Keep this value on upgrades. This creates
`bifrost-move-2` as an additional Service selecting the same pod. Telegram uses
its qualified name, not the cached hostname; OpenWA keeps using `bifrost`.

## Build the three images

On OrbStack, start the app, enable Kubernetes and verify `kubectl config
current-context`, `kubectl get nodes,sc` and `docker context show` before making
changes. Local images must be visible to the node. Otherwise push private,
immutable tags and override `images.bridge`, `images.telegram` and `images.openwa`.
Use a new tag for every bridge rebuild, even when the chart has not changed.

```sh
make helm-check
docker build -t local/bifrost-go:server-v3 .
docker build -f deploy/telegram-api.Dockerfile -t local/bifrost-telegram-api:7232881b39df .
docker build -t local/bifrost-openwa:fork-6ef0ab6e9 \
  'https://github.com/veryshyjelly/OpenWA.git#6ef0ab6e9d82751c62aefe93767ec1497ccefe6a'
```

## Prepare storage

For a **new** account only, run `make configure` and supply Telegram API ID/hash
in `.go.env`. For a transfer, use the existing private environment, retaining the
account, encryption key, passwords, pepper, API keys, webhook secret, bot tokens
and native IDs. Never regenerate an existing installation. Use literal, unquoted
`KEY=value` lines; the bridge DB password must be URL-safe as generated. The
chart selects individual keys and never reads secrets from Helm values. The
phase controls ingress and dispatch; tuning is under `bridge` in values.yaml.

```sh
kubectl create namespace bifrost
kubectl -n bifrost create secret generic bifrost-env --from-env-file=.go.env \
  --dry-run=client -o yaml | kubectl apply -n bifrost --server-side --field-manager=bifrost-env -f -
helm install bifrost deploy/helm/bifrost -n bifrost
kubectl -n bifrost rollout status deployment/postgres
```

Use the same server-side field manager for every Secret update. If an older
Secret has another owner, review ownership and values privately before resolving
conflicts; do not force an overwrite. Only PostgreSQL starts. Initialization creates two non-superuser roles and two
databases on an empty volume. Changing the Secret is not password rotation.
Other claims may stay Pending until a restore pod or provider mounts them.

## Existing account only: offline transfer

1. Disable old automatic restarts. Drain and stop the bridge, then both providers
   and the dedicated Redis writer. Check for active connections; never stop an
   unrelated database. Keep PostgreSQL available for logical backups. Separate
   installations do **not** share the runtime ownership lock.
2. Outside the repository, with `umask 077`, take `pg_dump -Fc` of `bifrost` and
   `openwa` from the quiesced source. Keep the private configuration and all four
   stopped volume roots from the same checkpoint. With Python 3.11+ run
   `python3 deploy/transfer/transfer-assets.py pack ROLE SOURCE_DIRECTORY CHECKPOINT`
   for `media`, `openwa-data`, `telegram-data`, and `redis`. Use the volume roots,
   not their parent. Reject special files, unsafe links and stale browser locks;
   never bypass the verifier. Securely transfer and independently verify file
   checksums, including both dumps and all manifests. Keep an encrypted backup.
3. Check the destination databases and four asset volumes are empty. Restore into
   matching application roles, **without** starting Bifrost or applying migrations
   first. Use the same PostgreSQL major version and compatible collation.

```sh
set -e
: "${CHECKPOINT:?set an absolute private checkpoint directory}"
for db in bifrost openwa; do
  kubectl -n bifrost exec -i deploy/postgres -- pg_restore --exit-on-error \
    --single-transaction -U "$db" -d "$db" <"$CHECKPOINT/$db.dump"
done
sh deploy/transfer/restore-volumes.sh bifrost "$CHECKPOINT"
```

Keep deployment automation paused throughout the restore. The script checks
for pod references (including terminating pods) before and after starting the
restore pod. The one-off pod checks mounts, refuses existing content and rehashes all entries
before publication. A failed restore leaves staging for inspection. Do not retry
against partial claims. Compare table counts, schema versions, identity evidence,
pending work and uncertain effects to the source before activation. Do not clear
unknown sends, rerun hosted bot logout, reset delivery keys or recreate sessions.

## Pair, verify and activate

Choose **one** path. Do not use the new-account path on a restored subscription:
OpenWA can exhaust its delivery retries while the receiver is absent.

### New account only

```sh
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=providers
kubectl -n bifrost rollout status deployment/openwa
kubectl -n bifrost port-forward --address 127.0.0.1 service/openwa 2785:2785
```

Use `http://127.0.0.1:2785` locally (or tunnel that loopback port over SSH).
Privately read `/app/data/.api-key` in the OpenWA container, pair and create a
scoped API key. Complete `.go.env`, then update the Secret without storing
credentials in Git, shell history or Helm:

```sh
kubectl -n bifrost create secret generic bifrost-env --from-env-file=.go.env \
  --dry-run=client -o yaml | kubectl apply -n bifrost --server-side --field-manager=bifrost-env -f -
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=serve
kubectl -n bifrost rollout status deployment/bifrost
```

`serve` applies migrations and checks database identity with ingress and dispatch
disabled. Continue at **Verify and activate**.

### Restored account only

Check the original account, session, owner and signing secrets **before** enabling
writes. Confirm the saved subscription targets `http://bifrost:3210/webhooks/openwa`.
Start authenticated durable ingress without providers, then bring up providers
without replacing the receiver. `buffer` and `verify` run the diagnostic server
with ingress enabled, no worker, scheduler, logout or webhook registration.

```sh
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=buffer
kubectl -n bifrost rollout status deployment/bifrost
kubectl -n bifrost exec deploy/bifrost -c bifrost -- bifrost healthcheck
# Only after the receiver is healthy:
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=verify
kubectl -n bifrost rollout status deployment/openwa
kubectl -n bifrost port-forward --address 127.0.0.1 service/openwa 2785:2785
```

To allow redrive during replacement outages, if your privacy policy permits,
add `--set webhookFailurePayloadRetentionHours=24` to the **verify** upgrade
before OpenWA starts. This stores sensitive terminal failure bodies in the
provider database for replay; the default is zero and is not retroactive.
On the private dashboard start only the saved session. Do not log out or
recreate it. Scan a new QR only if required.

### Verify and activate

```sh
kubectl -n bifrost rollout status deployment/telegram-api
kubectl -n bifrost exec deploy/bifrost -c bifrost -- bifrost check-openwa
kubectl -n bifrost exec deploy/bifrost -c bifrost -- bifrost check-telegram
```

Check the intended session and identity before enabling automatic startup. Keep
the selected phase (`serve` for new or `verify` for restored); changing only
`openwaAutoStart` replaces the gateway. Wait for the saved session to be ready.

```sh
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set openwaAutoStart=true
kubectl -n bifrost rollout status deployment/openwa
kubectl -n bifrost exec deploy/bifrost -c bifrost -- bifrost check-openwa
kubectl -n bifrost exec deploy/bifrost -c bifrost -- bifrost check-telegram
# Only after both checks pass and check-openwa reports ready=true:
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=run
kubectl -n bifrost rollout status deployment/bifrost
kubectl -n bifrost get pods,pvc
```

`run` uses `/readyz` after native bootstrap. The bridge service publishes
not-ready addresses for authenticated callback buffering. Test both directions
with an authorized conversation. `getMe` alone does not test inbound commands.
Send `/status` privately to the master bot; if replies are missing check the
local API's `getWebhookInfo` for pending updates, the last error and the resolved
address. Compare it to the ClusterIP of the Service in the webhook URL (`bifrost`
or the configured alias). Never drop pending updates or
publish bot URLs. A failed job can also hold later work in a single topic even
when private commands succeed. The single worker expires [delivered local
copies](HISTORY-ATTACHMENTS.md); do not use ephemeral media for unresolved jobs.

### Reconcile gateway deliveries

`run` replaces the diagnostic pod. A long replacement, failed bootstrap or
provider shutdown can outlast automatic retries. Check for failures after every
cutover, including maintenance. Through the private OpenWA API with a suitably
scoped admin key, inspect `GET /api/webhooks/delivery-failures?sessionId=SESSION`
(page with `limit` and `offset`). Match the session, subscription, destination,
cutover interval and saved delivery evidence; allow pending outbox retries to
settle. Once the receiver is healthy, redrive only reviewed, replayable rows
with `POST /api/webhooks/delivery-failures/redrive` and a body like
`{"sessionId":"SESSION","webhookId":"HOOK","ids":["FAILURE_ID"]}`. This sends
real events with their stored idempotency keys. Check the result, list failures
again and verify admissions before declaring success. Never manufacture new
keys. For non-replayable gaps, compare source history and receipts and recover
only confirmed missing messages through scoped history; keep unresolved events
and uncertain sends for review. History cannot reproduce every event type.

## Upgrades and recovery

Use `helm upgrade` with the same namespace and explicit phase, preserving image,
volume and session options. Deployments replace rather than overlap pods. Never
scale out. Pause external reconcilers. For maintenance stop dispatch first,
then providers, then the receiver. Wait for actual pod termination at each step:

```sh
set -e
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=verify
kubectl -n bifrost rollout status deployment/bifrost
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=buffer
kubectl -n bifrost wait --for=delete pod -l 'app.kubernetes.io/name in (openwa,telegram-api,redis)' --timeout=180s
helm upgrade bifrost deploy/helm/bifrost -n bifrost --reuse-values --set phase=storage
kubectl -n bifrost wait --for=delete pod -l app.kubernetes.io/name=bifrost --timeout=180s
```

Confirm there are no writers before backups. Keep PostgreSQL and all asset
claims together. Resume with the restored-account path, keeping the callback
suffix and original session; automatic startup may already be enabled.
A Helm rollback cannot roll back migrations or provider state. Never
restart an old checkpoint after new activity; quiesce again and reconcile the
latest state first. See [runtime ownership](RUNTIME.md) and [review
controls](TOPIC-RECONCILIATION.md).

PVCs are marked `keep` on uninstall. This is not a backup and cannot prevent
namespace deletion, disk loss or deletion of the underlying PV. Do not uninstall
for routine upgrades. On OrbStack, enable startup at login; a cold boot may still
require login and disk unlock. Check readiness after reboot.
