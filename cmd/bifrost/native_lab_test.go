//go:build native_lab

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/veryshyjelly/bifrost/internal/history"
	"github.com/veryshyjelly/bifrost/internal/providers/whatsmeow/demand"
)

func TestNativeLabRequiresExplicitSecondary(t *testing.T) {
	t.Setenv("OPENWA_API_KEY", "private-gateway-key")
	for _, tc := range []struct{ session, flag, want string }{
		{"secondary-lab", "", "explicit secondary"}, {"primary", "secondary-only", "explicit secondary"}, {"secondary-lab", "secondary-only", "refuses OpenWA"},
	} {
		t.Setenv("BIFROST_SESSION_ID", tc.session)
		t.Setenv("BIFROST_LAB_DISPATCH", tc.flag)
		err := run(t.Context(), []string{"run-native-lab"})
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-gateway-key") {
			t.Fatal("unsafe selection")
		}
	}
	if rows, err := (unavailablePhoneHistory{}).History(t.Context(), history.Request{Count: 1}); rows != nil || !errors.Is(err, demand.ErrIncomplete) {
		t.Fatal("reported false history success")
	}
}

func TestSecondaryBuildRefusesPrimary(t *testing.T) {
	for _, cmd := range []string{"inspect-native", "check-native", "run-native", "pair-native", "retire-native"} {
		if err := run(t.Context(), []string{cmd}); err == nil || !strings.Contains(err.Error(), "disabled in lab builds") {
			t.Fatal(cmd, err)
		}
	}
}
