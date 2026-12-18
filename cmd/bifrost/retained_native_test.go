//go:build !native_lab

package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/config"
	"github.com/veryshyjelly/bifrost/internal/secrets"
)

func TestRetainedNativeRequiresExplicitSelection(t *testing.T) {
	for _, cmd := range []string{"inspect-native", "check-native", "run-native", "pair-native", "retire-native"} {
		t.Setenv("BIFROST_NATIVE_TRANSITION", "")
		if err := run(t.Context(), []string{cmd}); !errors.Is(err, errTransition) {
			t.Fatal(cmd, err)
		}
		t.Setenv("BIFROST_NATIVE_TRANSITION", "retained-account")
		t.Setenv("BIFROST_SESSION_ID", "secondary-lab")
		if err := run(t.Context(), []string{cmd}); !errors.Is(err, errTransition) {
			t.Fatal(cmd, err)
		}
	}
}
func TestRetainedNativeChecksOriginalAccount(t *testing.T) {
	ctx := t.Context()
	const account = "fixture-account"
	key := [32]byte{7}
	store, view := runtimeTestStoreWithKey(t, account, key)
	proof := strings.Repeat("hook", 8)
	token := "11:" + strings.Repeat("x", 32)
	admin := strings.Repeat("admin", 8)
	n := config.NativeRuntime{Runtime: config.Runtime{Config: config.Config{AccountID: account, EncryptionKey: key, OwnerID: 101, MasterBotID: 11, ManagementChatID: -100, AdminToken: admin, OpenWASession: "stable"}, MasterToken: token}, ExpectedPhone: "12025550123"}
	if verifyTransition(ctx, store, n, proof) == nil {
		t.Fatal("accepted missing identity")
	}
	api := "TELEGRAM_API_ID=12345\nTELEGRAM_API_HASH=" + strings.Repeat("ab", 16) + "\n"
	bridge := api + "BIFROST_ACCOUNT_ID=fixture-account\nBRIDGE_ENCRYPTION_KEY=" + hex.EncodeToString(key[:]) + "\nTELEGRAM_OWNER_ID=101\nTELEGRAM_MANAGEMENT_CHAT_ID=-100\nTELEGRAM_MASTER_TOKEN=" + token + "\nBRIDGE_ADMIN_TOKEN=" + admin + "\nOPENWA_WEBHOOK_SECRET=" + proof + "\nOPENWA_SESSION_ID=stable\n"
	raw, _ := json.Marshal(struct{ Bridge, Telegram []byte }{[]byte(bridge), []byte(api)})
	cipher, _ := secrets.New(key)
	sealed, err := cipher.Seal(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = view.Exec(ctx, `INSERT INTO legacy_imports(account_id,archive_digest,sqlite_digest,manifest,configuration_ciphertext,report,activated_at) VALUES($1,$2,$2,'{}',$3,'{}',now())`, account, strings.Repeat("a", 64), sealed); err != nil {
		t.Fatal(err)
	}
	if _, err = view.Exec(ctx, `INSERT INTO whatsapp_self(account_id,person_id) VALUES($1,$2)`, account, n.ExpectedPhone+"@c.us"); err != nil {
		t.Fatal(err)
	}
	if err := verifyTransition(ctx, store, n, proof); err != nil {
		t.Fatal(err)
	}
	if verifyTransition(ctx, store, n, strings.Repeat("z", 32)) == nil || n.WebhookSecret != "" {
		t.Fatal("webhook proof not isolated")
	}
	for _, change := range []func(*config.NativeRuntime){
		func(c *config.NativeRuntime) { c.ExpectedPhone = "12025550124" }, func(c *config.NativeRuntime) { c.AccountID = "other" }, func(c *config.NativeRuntime) { c.EncryptionKey[1]++ }, func(c *config.NativeRuntime) { c.MasterToken += "x" }, func(c *config.NativeRuntime) { c.OwnerID++ }, func(c *config.NativeRuntime) { c.ManagementChatID-- }, func(c *config.NativeRuntime) { c.OpenWASession = "other" }, func(c *config.NativeRuntime) { c.AdminToken += "x" },
	} {
		bad := n
		change(&bad)
		if !errors.Is(verifyTransition(ctx, store, bad, proof), errTransition) {
			t.Fatal("accepted changed identity")
		}
	}
}
