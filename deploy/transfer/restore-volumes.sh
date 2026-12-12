#!/bin/sh
# From a trusted, verified checkpoint, with the chart in its storage phase.
set -eu
namespace=${1:?Specify the dedicated namespace}
checkpoint=${2:?Specify the private checkpoint directory}
transfer=$(dirname "$0")
roles='media openwa-data telegram-data redis'
for role in $roles; do
    test -s "$checkpoint/$role.tar.gz" && test -s "$checkpoint/$role.manifest.json" || exit 1
done
k() { kubectl -n "$namespace" "$@"; }
# Do not restore over scaled-down workloads or a release in transition.
for app in bifrost telegram-api openwa redis; do
    workload=$(k get deployment "$app" --ignore-not-found -o name)
    test -z "$workload"
done
# A deleted Deployment can leave terminating pods, and ReadWriteOnce does not
# exclude another writer on the same node. Include pods of every owner/phase.
check_claims() {
    mounts=$(k get pods -o 'go-template={{range .items}}{{$pod := .metadata.name}}{{range .spec.volumes}}{{with .persistentVolumeClaim}}{{$pod}} {{.claimName}}{{"\n"}}{{end}}{{end}}{{end}}')
    while read -r pod claim; do
        case "$claim" in
            bridge-media|openwa-data|telegram-data|redis-data)
                if [ "$pod" != "$1" ]; then
                    echo "Refusing restore: pod $pod still references $claim" >&2
                    exit 1
                fi ;;
        esac
    done <<EOF
$mounts
EOF
}
check_claims ''
k create -f "$transfer/restore-pod.yaml"
k wait --for=condition=Ready pod/bifrost-restore --timeout=180s
check_claims bifrost-restore
run() { k exec -i bifrost-restore -- "$@"; }
run python - <<'PY'
from pathlib import Path
mounts = {line.split()[4] for line in Path('/proc/self/mountinfo').read_text().splitlines()}
for role in ('media', 'openwa-data', 'telegram-data', 'redis'):
    volume = Path('/restore', role)
    if str(volume) not in mounts:
        raise SystemExit('Missing volume mount')
    if any(volume.iterdir()):
        raise SystemExit('Refusing non-empty volume')
PY
run sh -c 'umask 077; cat >/tmp/transfer.py' <"$transfer/transfer-assets.py"
for role in $roles; do
    run sh -c 'umask 077; cat >/tmp/archive' <"$checkpoint/$role.tar.gz"
    run sh -c 'umask 077; cat >/tmp/manifest' <"$checkpoint/$role.manifest.json"
    run python /tmp/transfer.py restore "$role" /tmp/archive /tmp/manifest "/restore/$role/.staging"
done
# Publish only after all four rehashes. The gateway and queue entrypoints fix
# their own ownership. The two unprivileged consumers both use UID 1000.
run python - <<'PY'
import os
from pathlib import Path
for volume in Path('/restore').iterdir():
    stage = volume / '.staging'
    if list(volume.iterdir()) != [stage] or (stage / '.staging').is_symlink() or (stage / '.staging').exists():
        raise SystemExit('Unexpected restore content')
    volume.chmod(0o700)
    for item in stage.iterdir():
        item.rename(volume / item.name)
    stage.rmdir()
    if volume.name in ('telegram-data', 'media'):
        for item in volume.rglob('*'):
            os.chown(item, 1000, 1000, follow_symlinks=False)
        os.chown(volume, 1000, 1000)
PY
k delete pod bifrost-restore --wait=true
