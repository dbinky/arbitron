# 0218: a recorded gate failure counts as test-defect evidence

- **Source:** DR-097, answered 1A by the owner on 2027-01-01
- **Status:** Accepted
- **Refines:** 0066, 0203

## Decision

The test-defect fix normally begins by running the flaky test 20 times at the base and needs at least one failure. That base repeat may be replaced by a gate record. A gate run from the last 14 days counts if its evidence names this exact test in its list of tests that failed and then passed alone. The check reads that record from the trusted evidence store, never from anything the doer writes. If there is no such record, the base repeat runs as before.

The rest of the test-defect path is unchanged: only the test's own file may change, the test must pass 20 of 20 times at the head, and the normal gates and a cross-family review still apply.

## Consequences

Flakes that fail only while the full suite loads the host, such as the concurrent installation-secret test and the gates semaphore test, can be fixed through the test-defect path. The rule is built as an ARB slice on main. The two fixes that ended as not reproduced on 2027-01-01 are relaunched after it is live.
