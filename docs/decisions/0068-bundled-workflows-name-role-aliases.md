# 0068: Bundled workflows name role aliases

- **Source:** DR-023, question 1 (answered 1A, 2026-12-14)
- **Status:** Accepted
- **Applies to:** every bundled sample, the ARB-* workflows, their export mirror, the default profile list

## Decision

The bundled default profiles are one short list named by role: planner, doer, judge, second-judge, rescue, interviewer, toil. The default-profiles slice's design fixes the final list. Each carries family, backend, effort and context window, and every shipped sample and ARB-* workflow names roles, not one install's aliases.

The live ARB-* workflows and their export mirror keep today's aliases until the remote-runners epic is merged and promoted. Until then the build that copies ARB-* into `samples/` maps each exported alias to its role through a checked-in table, with a test that every alias is mapped. Live adoption of the role names is one later PR, applied when no ARB-* run is in flight.

## Consequences

An adopter points the method at their models by editing about seven profiles, not 32. Every sample manifest needs one pass to rename its aliases, and existing servers need a migration note: samples are seeded create-if-absent, so existing servers keep their live copies and profiles. The live ARB-* set does not change mid-epic.
