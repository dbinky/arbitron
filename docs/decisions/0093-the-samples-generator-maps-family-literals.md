# 0093: The samples generator rewrites family literals from the alias table

- **Source:** DR-035, question 1 (answered 1A, 2026-12-15)
- **Status:** Accepted
- **Applies to:** the ARB samples generator (decisions 0085, 0087); METHOD-S4
- **Amended by:** 0142 (DR-065 question 2, answered 2A): the generator also rewrites the bundled descriptions and node labels, each listed in its table with its live text; the listed route rewrites come from 0102 and 0110.

## Decision

The alias table also gives each role's family token (coder, rescue, reviewer and planner: `claude`; judge: `gpt`). The generator rewrites a family literal only where it names the family of a profile it maps; every literal in the live graphs is either mapped or listed as deliberately kept, and the drift test says which. The live copies are not changed.

## Consequences

The generator understands the graphs' family literals as well as profile names.
