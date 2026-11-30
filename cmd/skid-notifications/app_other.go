//go:build !darwin || !cgo

package main

import (
	"context"
	"errors"
)

var unsupported = errors.New("native notifications require macos with cgo")

func run(context.Context, string, string) error {
	return unsupported
}

func defaultPaths() (string, string, error) {
	return "", "", unsupported
}

func registerApplication(string) error {
	return unsupported
}

func stopApplication(string) error {
	return unsupported
}
