//go:build !native_lab

package main

import (
	"context"
	"errors"
)

func runNativeLab(context.Context) error {
	return errors.New("native lab dispatch is disabled in this build")
}
