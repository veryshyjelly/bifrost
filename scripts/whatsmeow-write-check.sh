#!/bin/sh
# White-box probe, not a fork. Compile the selected SDK sources unchanged, with
# one package-local test to attach synthetic sockets. Never edit the module cache.
set -efu
work=$(mktemp -d "${TMPDIR:-/tmp}/bifrost-write.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
package=go.mau.fi/whatsmeow
src=$(go list -mod=readonly -f '{{.Dir}}' "$package")
files=$(go list -mod=readonly -f '{{join .GoFiles " "}} {{join .EmbedFiles " "}}' "$package")
for file in $files; do
    cp "$src/$file" "$work/"
done
cp internal/providers/whatsmeow/testdata/write_test.go "$work/"
go list -m -mod=readonly "$package"
set +f
go test -mod=readonly -race -timeout=60s -count=1 -v "$@" "$work"/*.go
