# 0171: race sharding merges with a known scanner gap

- **Source:** owner, in session, 2026-12-23, after GPT's fifth review of #316
- **Status:** Accepted
- **Applies to:** `@lib/arb` gates (race sharding, the gate container reaper)

## Decision

#316 merges once two small fixes land:

- the reaper refuses when its hidepid check itself fails;
- the TestMain count ignores `//` comment lines.

**Booked as a known risk:** a test whose name is not ASCII, declared on the same line after a block comment (`/* note */ func TestÜber(...)`), can escape the source scanner. In a package whose TestMain stops early (failfast), such a test could then go unrun without failing the gate.

That case is no worse than before sharding. A package the scanner cannot vouch for runs the plain race run, and the plain run is what every gate did before sharding.

**Follow-up (an ARB-fix):** read test names from the compiled test binary (`go test -race -list`) instead of scanning source text.
