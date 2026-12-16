# 0125: CI runs only on the project's own runners; never on GitHub-hosted runners

- **Source:** the owner, 2026-12-16, in the orchestrator session: no GitHub-hosted runners ever in this project; always use the local runners in WSL on the build host; a Windows-specific job gets a Windows runner on Windows; an ARM runner, if one is truly needed, is raised with the owner, who will help set one up on a laptop.
- **Status:** Accepted
- **Supersedes:** 0114
- **Applies to:** every job in .github/workflows/

## Decision

Every CI job runs on the project's self-hosted runners in WSL on the build host. A Windows-specific job runs on a Windows runner on the same machine. A job that needs ARM is raised with the owner first; the owner helps set up an ARM runner on a laptop. No job runs on a GitHub-hosted runner.

## Consequences

- 0114's move of the test job to ubuntu-latest is void; CI-S1 is rewritten to keep the test job local and fix its 120-minute timeouts there.
- The jobs still on GitHub-hosted runners on main (layout's classify and its third job, build, release's two jobs, the installers macOS job, and the fork-PR fallbacks in books, installers and layout) move to local runners through ARB runs. How fork pull requests and the macOS job are handled is DR-053.
