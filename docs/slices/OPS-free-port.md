---
slice: OPS-free-port
title: the promotion tests' disposable server takes a port no other socket holds, below the ephemeral range
root_test: tests/arb/ops-free-port.bats:the free port is below the ephemeral range and not held by any socket
entry_point: tests/ops/promote-disposable.bash
scope_paths: [tests/ops/promote-disposable.bash, tests/arb/ops-free-port.bats, docs/slices/OPS-free-port.md]
depends_on: []
produces: []
consumes: []
---

# OPS-free-port

`disposable_up` in `tests/ops/promote-disposable.bash` calls
`_disposable_free_port` before writing the disposable server's config and
starting it. The helper draws from 20000-39999 and accepts a port when
`ss -Hltn` finds no listening socket. Two CI runs on unrelated PRs failed
`tests/ops/promote-run.bats` with `bind: address already in use` (one at
port 33836). Linux's default ephemeral range is 32768-60999, as read from
`/proc/sys/net/ipv4/ip_local_port_range`. Outgoing connections can use local
ports in that range without listening on them. The ARB gate image also
lacks `ss`.

This is an ARB-slice (decisions 0116 and 0120). The root test belongs in
`tests/arb/` because the scripts gate runs `tests/arb/*.bats` and sample
bats suites. `Makefile` also runs that directory through `test-arb` and
runs the existing promotion suite through `test-ops`. This slice has no
prerequisite slice and requires no change to the gates or Makefile.

## Task 1: a free port is below the ephemeral range and checked against every socket

Write both tests in the red step, in the new file `tests/arb/ops-free-port.bats`,
and commit them together before changing the helper. Use the Bats `load`
pattern from `tests/ops/promote-run.bats` to load `../ops/promote-disposable.bash`
relative to `BATS_TEST_DIRNAME`. In the root's own body, use
`load "$BATS_TEST_DIRNAME/../../tests/ops/promote-disposable.bash"` (the same
file with its full repository-relative path present for the wiring gate).
Call `_disposable_free_port` directly from the test body. Define the root
once as a plain `@test` block with its exact title and its closing `}` at
column zero. The new suite needs only the port helper and test sockets.

- [ ] Write the failing root test `tests/arb/ops-free-port.bats:the free port is below the ephemeral range and not held by any socket`.
  Read the low end L of `/proc/sys/net/ipv4/ip_local_port_range`; skip with a
  clear message if L <= 21000. Call `_disposable_free_port` 200 times. Assert
  success, a single decimal port on stdout, and that each port is >= 20000,
  < L and < 32768. Check that the returned port is absent from the local
  address column in the readable TCP tables, regardless of socket state.
  Seed `RANDOM` in the shell that calls the helper so the draws are
  reproducible. Capture the helper's stdout by redirection to a test temp
  file so the function runs in that same shell.
- [ ] In the same test commit, add `tests/arb/ops-free-port.bats:a port held by a connected socket that is not listening is not returned`.
  Use a real connected loopback TCP socket fixture, for example an inline
  Python standard-library socket process in the test's temp directory.
  Choose P in [20000, min(32768, L)) so it is reachable by both the old and
  the new draw. Find a Bash `RANDOM` seed whose first value r is less than
  `min(32768, L) - 20000`, making P = 20000 + r the first draw with either
  modulus. Try another candidate seed if P is already occupied. Bind a
  client to P, connect it to a listener on a different port, accept the
  connection and keep both ends open. Wait for a bounded readiness signal
  before running the assertion. Verify the table has an established local
  port P and no listening socket on P. Reset `RANDOM` to the chosen seed
  immediately before calling `_disposable_free_port` directly in the same
  shell, capturing its output by redirection. Assert success, a port in the
  specified range, and that the returned port differs from P. Exercise this
  case with IPv4 and also with IPv6 when the kernel supports it, checking the
  respective table. Clean up and reap the fixture in teardown even when an
  assertion fails. Use only the real helper and kernel socket tables.
- [ ] Run `bats tests/arb/ops-free-port.bats` on the unchanged helper. Confirm
  both tests fail at their behavioural assertions (the root on an
  out-of-range port, the connected-socket test on returning P). Commit the
  two tests together in one test commit, before changing the helper.
- [ ] Change `_disposable_free_port` in `tests/ops/promote-disposable.bash`.
  Read L from `/proc/sys/net/ipv4/ip_local_port_range` and draw with
  `20000 + RANDOM % (min(32768, L) - 20000)`, using the upper bound
  exclusively. Return failure if the range cannot be read or is empty.
  For each draw inspect `/proc/net/tcp` and `/proc/net/tcp6`: skip headers,
  compare the candidate's four-digit hex port with the port after the colon
  in the `local_address` column (the second field), and reject an exact
  match in either table in any state. Read each available table, including
  IPv6 when present. Distinguish an unreadable table from a successful read
  with no matching rows. If neither table can be read, return failure with
  a message on stderr, without printing a port. Do not use `ss`. Keep the
  50-try limit, success output (the decimal port) and failure return after
  exhausting the attempts. `disposable_up` continues to use this helper.
- [ ] Run `bats tests/arb/ops-free-port.bats` and
  `bats tests/ops/promote-run.bats`; both must pass. Also run the named root
  alone with `bats --filter '^the free port is below the ephemeral range and not held by any socket$' tests/arb/ops-free-port.bats`
  and confirm it passes without a skip for the wiring gate. Tick this plan's
  boxes in `docs/slices/OPS-free-port.md` and commit.

NOTE: The scan checks TCP socket occupancy at selection time. There is still
an interval before the disposable server binds the selected port.
