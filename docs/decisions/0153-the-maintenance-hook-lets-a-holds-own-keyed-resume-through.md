# 0153: the maintenance hook lets a hold's own keyed resume through

- **Source:** DR-074, question 1 (answered 1A, 2026-12-21, by the owner)
- **Status:** Accepted
- **Applies to:** 0149; the METHOD-P10 maintenance hook and METHOD-P7 pause skill plans

## Decision

The plugin's maintenance hook reads the flag as JSON. A resume (`arb instance resume <id> --hold <key>`, or instance_resume with the same key) passes only when its key equals the flag's `hold` value. A resume without a key, with another key, or under a flag that is not valid JSON or has no `hold` is blocked. Every other action the hook blocks stays blocked while a flag exists.

## Consequences

- The pause skill can resume its own pauses under its flag, as 0149 requires; the server's key check (0134) still limits a key to the pauses it made.
- The key guards against mistakes, not against a session set on misusing it.
