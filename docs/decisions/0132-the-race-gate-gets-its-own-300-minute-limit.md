# 0132: the race gate gets its own 300-minute limit

- **Source:** DR-057, question 1 (answered 1A, 2026-12-17, by the owner)
- **Status:** Accepted
- **Applies to:** the ARB gates (gates.sh), ARB-fix and ARB-slice

## Decision

The race gate gets its own time limit, 300 minutes, separate from the ordinary Go test limit, which stays at 120 minutes. The composition root (`cmd/arbitron`) is raced whole, like every other package; nothing is excluded, so the race guarantee is unchanged.

## Consequences

- gates.sh reads a race-only limit (default 300m) for every `-race` run, base and head.
- The ARB-fix and ARB-slice node timeouts grow so a gate run that races `cmd/arbitron` at base and head fits.
- Epic fixes that reach `cmd/arbitron` take longer at the gate, but they can pass.
