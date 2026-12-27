package runner

import (
	"context"
	"time"
)

// RegistrationState is the boot-local built-in runner registration state.
type RegistrationState string

const (
	RegistrationPending RegistrationState = "pending"
	RegistrationFailing RegistrationState = "failing"
	RegistrationReady   RegistrationState = "ready"
)

// RegistrationStatus is the current boot's built-in runner registration state.
// Since is the time the status entered State and LastError is a sanitized
// stage-specific message, omitted when there is no registration failure.
type RegistrationStatus struct {
	State     RegistrationState
	LastError string
	Since     time.Time
}

// RegistrationReader is the passive read side of the boot-local registration
// coordinator. Status is a short-held snapshot; FirstSuccess closes once after
// the first complete Sync and never reopens.
type RegistrationReader interface {
	Status() RegistrationStatus
	FirstSuccess() <-chan struct{}
}

// RunnerList is the service list result: the authorized runner views plus the
// current boot's built-in registration status.
type RunnerList struct {
	Runners      []RunnerView
	Registration RegistrationStatus
}

// RunnerRegistrationError is the built-in runner's not-found error. It wraps
// ErrRunnerNotFound so existing error mapping is unchanged while carrying the
// same registration status as the list response.
type RunnerRegistrationError struct {
	Status RegistrationStatus
}

func (e *RunnerRegistrationError) Error() string { return ErrRunnerNotFound.Error() }
func (e *RunnerRegistrationError) Unwrap() error { return ErrRunnerNotFound }

type staticRegistrationReader struct{ status RegistrationStatus }

func (r staticRegistrationReader) Status() RegistrationStatus { return r.status }
func (r staticRegistrationReader) FirstSuccess() <-chan struct{} {
	return nil
}

// operationCallerContext carries the original caller context alongside a
// delegation-owned timeout (the bounded confirmation path), so the dispatcher
// can start a fresh post-registration operation timeout without losing the
// caller's own cancellation/deadline.
type operationCallerContext struct {
	parent context.Context
}

type operationCallerKey struct{}

// WithOperationCaller attaches parent as the caller context for an operation
// whose dispatcher-owned timeout starts after the registration phase.
func WithOperationCaller(ctx, parent context.Context) context.Context {
	if ctx == nil || parent == nil {
		return ctx
	}
	return context.WithValue(ctx, operationCallerKey{}, operationCallerContext{parent: parent})
}

func operationCaller(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	if v, ok := ctx.Value(operationCallerKey{}).(operationCallerContext); ok {
		return v.parent
	}
	return nil
}

// callerValuesContext keeps the dispatch context's values (step identity,
// placement and completion sinks) while taking cancellation and deadlines only
// from the original caller, never from a delegation-owned outer timeout.
type callerValuesContext struct {
	values context.Context
	parent context.Context
}

func (c callerValuesContext) Deadline() (time.Time, bool) { return c.parent.Deadline() }
func (c callerValuesContext) Done() <-chan struct{}       { return c.parent.Done() }
func (c callerValuesContext) Err() error                  { return c.parent.Err() }
func (c callerValuesContext) Value(key any) any           { return c.values.Value(key) }

func callerValues(ctx, caller context.Context) context.Context {
	if ctx == nil || caller == nil {
		return ctx
	}
	return callerValuesContext{values: context.WithoutCancel(ctx), parent: caller}
}
