# 0116: A slice whose change is not Go code names a repository path as its entry point

- **Source:** DR-047, question 1 (answered 1A, 2026-12-15, given in the method session as "take defaults on all open DRs" and relayed to the books)
- **Status:** Accepted
- **Applies to:** scripts/arb/lib/slice-check.sh, the wiring gate; CI-S1, METHOD-P0, METHOD-P0a and the plugin-skill slices

## Decision

slice-check accepts an entry_point that is a repository path (a script, a CI workflow, a plugin file) inside the slice's scope, present on base or created by the slice. The wiring gate requires the root test body to name that exact path and to execute it (a script) or load and parse it (a config or plugin file). The change is one ARB-slice on the gate scripts, judged with their trusted copies (0096).

## Consequences

The slices above wait for that gate slice. Loading and parsing a config file is a weaker proof than calling code; that is the nature of configuration.
