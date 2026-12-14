package main

import (
	"bytes"
	"context"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPairingConsole(t *testing.T) {
	var out bytes.Buffer
	if authorized("pair-secondary", strings.NewReader("CONNECT SECONDARY\n"), &out) || !authorized("pair-secondary", strings.NewReader("PAIR SECONDARY\n"), &out) {
		t.Fatal("pairing authorization not distinct")
	}
	encoder := filepath.Join(t.TempDir(), "encode")
	if err := os.WriteFile(encoder, []byte(`#!/bin/sh
[ "$*" = '-t ANSIUTF8 -o -' ] || exit 1
[ "$(cat)" = 'private-code' ] || { echo sensitive >&2; exit 1; }
echo rendered
`), 0700); err != nil {
		t.Fatal(err)
	}
	show := terminalQR(encoder, &out)
	if err := show(t.Context(), "private-code"); err != nil || !strings.HasSuffix(out.String(), "rendered\n") {
		t.Fatal("missing frame")
	}
	before := out.String()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if show(ctx, "private-code") != devicestore.ErrPair || show(t.Context(), "bad") != devicestore.ErrPair || out.String() != before || strings.Contains(before, "private-code") {
		t.Fatal("unsafe QR display")
	}
}
