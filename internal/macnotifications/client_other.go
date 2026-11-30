//go:build !darwin || !cgo

package macnotifications

import (
	"context"
	"errors"
)

func Setup(context.Context) error { return errors.New("native notifications require macos with cgo") }
