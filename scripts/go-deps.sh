#!/bin/sh
# Discover direct modules and Go tools from go.mod. Never float an untagged pin.
set -efu
case ${1:-} in
    preview|update) ;;
    *) echo 'usage: go-deps.sh preview|update' >&2; exit 2 ;;
esac

direct=$(go list -mod=readonly -m -f '{{if and (not .Main) (not .Indirect)}}{{.Path}}{{end}}' all)
tools=$(go list -mod=readonly -f '{{.Module.Path}}' tool)
# Module paths cannot contain spaces. Query once, then apply those exact versions.
# shellcheck disable=SC2086
versions=$(go list -mod=readonly -m -u -f '{{.Path}} {{.Version}} {{with .Update}}{{.Version}}{{end}}' $direct $tools)
stable() { printf '%s\n' "$1" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; }
mode=$1
changed=no
set --
while read -r name current next; do
    if ! stable "$current"; then
        printf '%s %s (manual review)\n' "$name" "$current"
        # Also constrain the solver if a different update asks for a newer pin.
        set -- "$@" "$name@$current"
    elif stable "$next"; then
        printf '%s %s -> %s\n' "$name" "$current" "$next"
        set -- "$@" "$name@$next"
        changed=yes
    fi
done <<VERSIONS
$versions
VERSIONS

if [ "$mode" = update ] && [ "$changed" = yes ]; then
    go get "$@"
    go mod tidy
    go mod verify
fi
