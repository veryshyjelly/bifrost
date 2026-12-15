// Command native-store is an offline store preflight, not a WhatsApp client.
package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	"github.com/veryshyjelly/bifrost/internal/postgres"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/devicestore"
)

func main() {
	actions := map[string]func(context.Context, string) error{
		"check":        devicestore.Check,
		"init":         devicestore.Initialize,
		"inbox-init":   devicestore.PrepareInbox,
		"inbox-check":  devicestore.CheckInboxSchema,
		"paired-check": checkPair,
	}
	if len(os.Args) != 2 || actions[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "use check, init, inbox-init, inbox-check or paired-check")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := actions[os.Args[1]](ctx, os.Getenv("BIFROST_DEVICE_DATABASE_URL")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(os.Args[1], "verified; no session started")
}

func checkPair(ctx context.Context, device string) error {
	account, phone := os.Getenv("BIFROST_ACCOUNT_ID"), os.Getenv("BIFROST_EXPECTED_PHONE")
	key, err := hex.DecodeString(os.Getenv("BRIDGE_ENCRYPTION_KEY"))
	if err != nil || len(key) != 32 || [32]byte(key) == [32]byte{} || account == "" || phone == "" || device == "" {
		return devicestore.ErrIdentity
	}
	bridge, err := postgres.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer bridge.Close()
	if _, err = devicestore.CheckInbox(ctx, bridge, account, device, phone, [32]byte(key)); err != nil {
		return devicestore.ErrIdentity
	}
	return nil
}
