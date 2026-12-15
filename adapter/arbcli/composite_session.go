package arbcli

import "context"

// compositeSession uses the same production handshake as generic requests.
// Handshake marks rc.handshook, so the first rc.Call does not send /health again.
func compositeSession(ctx context.Context, rc *RunContext, _ commandArgs) error {
	_, err := rc.Handshake(ctx)
	return err
}
