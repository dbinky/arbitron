# Pruning 02: the five `TestMCPShapes_<family>` tests

**Status: done. Five Go tests are removed from `cmd/arbitron`: `TestMCPShapes_Workflows`,
`TestMCPShapes_Instances`, `TestMCPShapes_Admin`, `TestMCPShapes_Providers` and
`TestMCPShapes_Interactive`. The owner approved the removal of these five, by name, on
2027-01-01.**

They ran the cases that `TestParityFixtures` also runs, through the same function
(`runShapeCase`). Every registered case stays. Also gone, because nothing else used them:
`runShapeGroup` and the families' tool lists.

Measured at commit `5cdf16fd`, each side alone, with `-coverpkg=./...`, on a busy machine
(the profiles are not stored):
`TestParityFixtures` took 605 s and the five took 704 s.

## a. Case names

`go test -json`: 303 cases on each side, all passed. The two sets of names
(`<tool>/<case>`, including the `dedicated-success` checks) are equal.

## b. Coverage

`TestParityFixtures` covers 10,573 statement blocks, the five 10,574. Seven blocks are reached
only by the five. For each, a fault was planted in the block and the named test failed:

| Block | What it is | Fault | Test that fails |
|---|---|---|---|
| `adapter/crypto/masterkey.go` 59-60, 60-63 | no key anywhere | return no error | `TestLoadMasterKey_MissingEverywhere` |
| `adapter/crypto/masterkey.go` 33-35 | the default keyring has no key | return a malformed key | `TestBundledDefaultProfiles_Root`, `TestModelStateKeyVerifierBackfillsLegacyInstallation` and three more that boot without a key |
| `domain/engine/group_coordinator.go` 145-147 | a second evaluation leaves | carry on | `TestGroupCoordinator_ConcurrentEvaluationReplaysLiveRefresh` |
| `domain/engine/group_coordinator.go` 159-162 | it asks for another pass | do not ask | the same test |
| `domain/engine/group_coordinator.go` 171-174 | the other pass runs | do not run it | the same test |
| `domain/engine/group_coordinator.go` 522-524 | the parent is not waiting here | report a wake | `TestGroupCoordinator_WakeParentIsNodeAddressed` |

The four `group_coordinator.go` blocks are a matter of timing, not of the key: two evaluations of
the same group must overlap in the `interactive_abandon_session` success case, which both sides run.
Run alone 12 times, `TestParityFixtures` reached all four once.

One fault in the default keyring is caught by none of the tests tried: returning a *valid* key.
The removed tests could not catch it either, because their cases pass with a key too.

## c. Running without a master key

`TestParityFixtures` always sets `ARBITRON_MASTER_KEY`. The Workflows, Instances and Admin tests
set none, nor did Interactive, except in its check of a sent message. In `initDomainWithModelDependencies` the key reaches two things:

- the cipher given to the connection store, which uses it only to seal a key on create or update
  and to open one on reveal;
- `RequireMasterKeyIfConnections`, which refuses to boot when connections are stored and there is
  no key.

**Today nothing behaves differently.** None of the cases that ran without a key stores or reads a
connection, and their profiles name none.

**A later change could.** If a handler of these tools starts to need the key, for example if
minting a token over MCP does, these cases no longer catch it: they now always have a key. The
tests in the second row of the table check only that a stack boots without one. This is the loss the
owner accepted.

## The browser

`TestParityFixtures` also pins a missing browser. CI runs this package with a real one, so there
the Instances, Admin, Providers and Interactive tests ran with Chrome. This was settled by reading,
not measured: the machine used has no browser. The only arrangement view these cases compare is
`instance_get`'s, and the seeded snapshots carry no saved revision, so `Reader.view` returns before
it looks at any arrangement result. `TestLayoutReader_RealBrowserWorkflowAndInstanceParity` checks
the view of an instance whose arrangement a real browser rendered.

## Why not `cmd/testprune`

[Decision 0211](../../../decisions/0211-tests-are-pruned-only-on-evidence.md) asks for evidence from
`cmd/testprune`, and allows no Go pruning until that tool sees coverage across packages. It was not
used here. This proof stands in for it because the removed tests called the same function on the
same table of cases as the test that stays, so no assertion and no input went away. Only the
environment differed, and a, b and c cover that, with coverage across all packages. It is not a
precedent for tests that merely look alike.
