# 0133: the gate container runs the sandbox suites; the scripts gate is judged against the base

- **Source:** DR-058, questions 1 and 2 (answered 1A, 2A, 2026-12-17, by the owner)
- **Status:** Accepted
- **Applies to:** the ARB gates (gate-container.sh, gates.sh)

## Decision

1. The gate container runs under the dev container's seccomp profile (`deploy/dev/seccomp-dev.json`: Docker's default plus the namespace calls bubblewrap needs), so the harden sandbox suites really run there. It keeps everything else: no network, no credentials, all capabilities dropped, no-new-privileges.
2. The scripts gate is judged against the base, test by test, as the Go test gate is. When a suite fails at the head, it runs again at the base in the same container. A test failing at both is excused and named in the gate's detail. A test that passes at the base and fails at the head fails the gate. A new or vanished test is never excused.

## Consequences

- Script changes can pass while a test is red on main; the red test stays visible in every gate detail until it is fixed.
- Branch code in the throwaway, offline gate container can create user namespaces.

## Note (2026-12-18)

The base comparison is narrowed by 0143: a failing suite is compared with the base only if its file is byte-identical at base and head. Per 0144 the seccomp profile and the race limit land in their own PR first, and the comparison follows separately. How the profile reaches the trusted gate that judges its own slice is DR-068.
