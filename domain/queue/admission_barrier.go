package queue

// AdmissionBarrier blocks until every queue admission that passed its final
// clear hold read has registered its walker, then returns. Promotion's drain
// calls it while the flag stays raised: afterwards, no admission that read a
// clear hold is still in flight, so a walker report taken after it covers them
// all.
//
// It acquires and releases m.mu, the lock the final held read and
// InstanceStarter.StartInstance run under in both Evaluate and Enqueue. The
// starter contract is that StartInstance registers its walker before it
// returns (Engine.StartInstance does this in enterRunning, under the engine's
// walkersMu), so releasing m.mu is enough: any admission that already left its
// final clear read has registered by then, and one still inside it is waited
// for. A starter that registered asynchronously after returning would need the
// barrier to wait for that registration too; that is not the contract this
// code is written against.
func (m *Manager) AdmissionBarrier() {
	m.mu.Lock()
	m.mu.Unlock()
}
