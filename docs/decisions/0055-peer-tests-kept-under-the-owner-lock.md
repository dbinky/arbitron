# 0055: Multi-process tests keep their assertions under the owner lock

- **Source:** the owner, 2026-12-09, choosing among reworking, retiring, or locking `serve` only, once an experiment showed about 20 tests run a second live process on one database
- **Status:** Accepted
- **Applies to:** the `cmd/arbitron` tests touched by DBLOCK-S1-owner (decision 0052)

## Decision

The tests that run two live processes on one database (layout and sample-seed peer, crash, race, rename and swap tests) keep every assertion. Their in-process second party is built through an unexported, test-only `unownedTestPeer` option that takes no owner lock; a guard test fails if any non-test file sets it. Where the real binary is a party, the binary owns the lock. The test that boots `serve` and a peer `arbitron mcp` asserts the peer is refused while `serve` lives and runs its peer checks after `serve` exits. Simulated crashes release the lock, as a dead process would.

## Consequences

The crash and recovery coverage stays. Two live processes on one database no longer happen in production (0052); these tests now model a crashed or departed peer.
