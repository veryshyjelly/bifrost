//go:build !native_lab

package main

import (
	"strings"
	"testing"
)

func TestNormalBuildRefusesNativeDispatch(t *testing.T) {
	t.Setenv("BIFROST_SESSION_ID", "secondary-lab")
	t.Setenv("BIFROST_LAB_DISPATCH", "secondary-only")
	if err := run(t.Context(), []string{"run-native-lab"}); err == nil || !strings.Contains(err.Error(), "disabled in this build") {
		t.Fatal("default build accepted lab selection")
	}
}
