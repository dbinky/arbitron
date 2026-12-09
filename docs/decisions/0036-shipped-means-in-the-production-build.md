# 0036: Shipped means in the production build

- **Source:** DR-012, question 2 (answered 2B, 2026-12-08)
- **Status:** Accepted
- **Applies to:** the shipped/test-side line in [0035](0035-vitest-reproduction-changes-one-variable.md)

## Decision

A dashboard file is shipped when it is a module in the graph of the production `vite build`, taken from both the base build and the head build. Every other file under `dashboard/` is on the test side. Go keeps its current rule.

## Consequences

The check reads the module list of a build the gates already make. A file that both ships and serves as a test's expectation is a residual for the judge.
