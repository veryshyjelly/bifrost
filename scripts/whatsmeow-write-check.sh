#!/bin/sh
# White-box probe, not a fork. Compile the selected SDK sources unchanged, with
# package-local tests to attach synthetic sockets. Never edit the module cache.
set -efu
# A hidden workspace under the main module permits importing internal/delivery
# and internal/postgres without a module replacement or a second Go module.
mkdir -p bin
work=$(mktemp -d ./bin/.bifrost-write.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
package=go.mau.fi/whatsmeow
src=$(go list -mod=readonly -f '{{.Dir}}' "$package")
files=$(go list -mod=readonly -f '{{join .GoFiles " "}} {{join .EmbedFiles " "}}' "$package")
for file in $files; do
    cp "$src/$file" "$work/"
done
set +f
cp internal/providers/whatsmeow/testdata/*_test.go "$work/"
if [ "${1:-}" = --admission ]; then
    shift
    cp internal/providers/whatsmeow/testdata/admission/*_test.go "$work/"
fi
go list -m -mod=readonly "$package"
go test -mod=readonly -race -timeout=60s -count=1 -v "$@" "$work"/*.go
