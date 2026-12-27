package runner

import "time"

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
