# 0062: The loader refuses an ambiguous config, for every command

- **Source:** DR-018, question 1 (answered 1A, 2026-12-13)
- **Status:** Accepted
- **Applies to:** `adapter/config` (the shared loader), every `arbitron` command that loads a config

## Decision

The shared config loader refuses, at startup and for every command, the inputs it would decode in map order: sibling keys that differ only in case or Unicode folding, and an `ARBITRON_` variable that is both a value and a parent of another. Its message names no key, variable or value. An ARB run on main makes the change, with one test per case.

## Consequences

`serve` can no longer start with settings that depend on map order. A config that relies on one of these inputs (none known) stops starting until it is fixed. `config resolve` already refuses the same inputs; its refusal moves to the shared loader.
