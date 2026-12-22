# 0162: the one-family refusal covers every ARB- workflow

- **Source:** DR-075, question 2 (answered 2A, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** 0086; the METHOD-S2 slice

## Decision

On an install with only one model family, every run of a workflow whose name starts with `ARB-` is refused, whatever profiles it names and whichever scope it comes from. A private copy that keeps its name is refused too; a copy renamed to something else is not. No new record of a workflow's origin is needed.
