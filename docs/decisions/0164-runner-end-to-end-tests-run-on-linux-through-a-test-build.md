# 0164: runner end-to-end tests run on Linux through a test build

- **Source:** DR-076, question 1 (answered 1B, 2026-12-22, by the owner)
- **Status:** Accepted
- **Applies to:** the remote-runners epic branch; the runner's hello and its end-to-end tests

## Decision

The runner end-to-end tests run in Linux CI. A build-tagged test hook lets the runner binary built for those tests report macOS in its hello. A shipped runner cannot use the hook and still reports its real OS, and the hub keeps refusing every runner that is not macOS.
