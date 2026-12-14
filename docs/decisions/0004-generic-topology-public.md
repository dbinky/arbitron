# 0004: Generic deployment topology stays public

- **Source:** DR-001, question 4 (answered 4A, 2026-12-02)
- **Status:** Accepted

## Context

The method and its books are public. A reviewer asked to move deployment details (default ports, a dev container beside prod, the owner's machine as the first remote runner) into private notes.

## Decision

Generic topology stays public as part of the method. Host names, addresses, network and firewall details, other projects and other people stay out, enforced by the redaction check on every bookkeeping PR and in the pre-push hook.

## Consequences

Readers learn the shape of the setup, which is the point of publishing the method; nothing that identifies a host, network or person is published.
