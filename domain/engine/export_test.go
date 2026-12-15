package engine

import "context"

// ResolveNodeBinding exposes resolveNodeBinding to the external engine_test
// package, so seam tests can compare the displayed binding with what the real
// executors select.
var ResolveNodeBinding = resolveNodeBinding

// SetContextAfterFunc swaps the caller-bridge registration claimTurn uses, so
// a test can observe that each registration is unregistered; the returned
// func restores it.
func SetContextAfterFunc(f func(context.Context, func()) func() bool) (restore func()) {
	old := contextAfterFunc
	contextAfterFunc = f
	return func() { contextAfterFunc = old }
}
