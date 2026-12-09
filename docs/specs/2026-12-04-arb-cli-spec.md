# `arb` CLI — Product Specification

## Purpose

Enable agents, operators, and scripts to perform every supported MCP operation from the `arb` command line and receive the same answer. Users can author, run, inspect, and administer workflows without configuring an Arbitron MCP connection.

Complete capability coverage, consistent responses across MCP and REST, and compatibility repairs form one feature.

## Users

- **Agents** working through different coding harnesses, discovering commands when needed.
- **Script authors** automating workflows, gates, and operational tasks.
- **Local operators** managing workflows and server settings from a shell.

Local mode is the supported, tested deployment target.

## Features

### Complete capability coverage and consistent answers

Every retained MCP capability is available through REST and `arb`. Equivalent requests produce equivalent JSON answers, including field names, derived information, visibility restrictions, and redactions.

The nonfunctional MCP subscription tools are removed. CLI watch commands provide live observation.

Dashboard read-only views (dashboard statistics, graph state, and layout views), authentication flows, and inbound webhook handling do not require CLI equivalents. MCP capabilities that retry automatic workflow and instance layout are retained and require REST and `arb` equivalents. CLI-specific discovery and observation commands are permitted.

### Workflow operation and administration

Users can:

- Create, validate, inspect, update, and manage workflows and their supporting content, including the shared library.
- Trigger runs, inspect progress, traces, and variables, and pause, resume, retry, and rerun them.
- Participate in interactive workflow conversations and retrieve conversation history.
- Retry automatic workflow and instance layout.
- Manage all other capabilities available through retained MCP tools, including profiles, connections, schedules, settings, notifications, and policies.

Coverage is defined by the complete retained MCP capability set, rather than only these examples.

### Command discovery and input

Commands follow a consistent noun-and-action pattern. Identifiers are positional arguments; additional options use named flags.

Built-in help explains commands and their options. A single discovery command provides the complete command inventory in machine-readable form.

Users can supply documents and content from files or standard input. Trigger inputs support both simple string values and typed values, with explicitly supplied individual inputs taking precedence.

Secrets are accepted through environment variables, files, or standard input, never as command-line flag values, and are never echoed. The existing deployment token convenience described below accepts tokens only through the environment. Times use an unambiguous standard representation. Listing commands support explicit limits and offsets without automatic pagination.

### Output and scripting

JSON is the default output, readable in a terminal and compact when redirected. Optional plain, uncoloured tables support human inspection; table columns are not a stable scripting contract. A quiet option returns only the identifier from creation and trigger operations.

Errors are machine-readable and go to standard error. Watch commands emit one machine-readable event per line.

Documented exit codes distinguish:

| Code | Meaning |
|---|---|
| 0 | Success; a watched run completed successfully |
| 1 | Unexpected error or incompatible server version |
| 2 | Invalid command usage |
| 3 | Requested resource not found |
| 4 | Authentication or permission refusal |
| 5 | Rejected input, validation failure, or conflict |
| 6 | Server unreachable or server failure |
| 7 | Watched run failed or was cancelled |
| 8 | Watch or interactive-response timeout |

Scripts can determine these outcomes from the exit code alone.

### Watching and interactive conversations

Users can watch a run until it finishes, optionally including spawned children and setting a timeout. Watching an already finished run immediately reports its final state.

Users can also watch server-wide events visible to them until interrupted. Dropped live connections receive three reconnection attempts with increasing delays before reporting connection failure.

Sending an interactive message waits for and prints the assistant’s completed reply by default. Users can instead return immediately after acceptance or set a waiting timeout. Conversation history remains separately available.

### Server selection, compatibility, and availability

Users can select a server per invocation, through the environment, or through persistent preferences, in that order; otherwise the CLI uses the default local server.

Users can trust an additional certificate authority for a local server. Certificate verification cannot be disabled.

The CLI reports its own and the server’s versions. It refuses an unsupported older server with a clear explanation naming both versions; a newer server is accepted.

The CLI does not start a missing server, cache responses, collect telemetry, or check for updates. Connection failures identify the server it tried.

### Deployment support and distribution

`arb` ships and installs alongside the Arbitron server for supported macOS and Linux platforms.

Local mode is the release’s supported, tested target. As a convenience, the CLI presents an existing token supplied through the environment to the server. This does **not** promise full support for authenticated deployments. Tokens cannot be supplied through command-line flags, and the CLI does not store credentials.

### Compatibility and rollout repairs

The release includes repairs to bundled samples, currently loaded workflows, shared-library content, installation and operational scripts, documentation, and agent operating instructions affected by changed responses or removed tools.

Operators receive a read-only check identifying loaded workflow and shared-library references to removed tools or obsolete response fields. Checks cover each operator server before and after rollout. Repairs preserve workflow behaviour and use the normal workflow update process.

Scripts use the complete REST capabilities or `arb` rather than relying on MCP communication. Documentation makes `arb` the default for agents and scripts while keeping MCP supported. Release notes explain the breaking MCP response changes and removed subscription tools.

Unclear permission differences, repairs requiring changed workflow behaviour, or dashboard changes requiring a product decision must be raised with the owner rather than silently resolved.

## Outcomes and success criteria

The feature is complete when:

1. Every retained MCP capability, including automatic workflow and instance layout retries, is available through REST and an `arb` command. Exceptions for dashboard read-only views, authentication flows, and inbound webhook handling do not exempt any retained MCP capability.
2. Equivalent operations return consistent answers and preserve existing access restrictions and secret redaction.
3. From a clean shell with `arb` and a running local server, an agent can create and validate a workflow, manage workflow and shared-library content, trigger and watch a run, answer an interactive step, inspect traces and variables, control run lifecycle, and manage profiles, connections, and schedules without MCP.
4. Help and machine-readable discovery provide enough information to use commands correctly.
5. Output, errors, exit codes, timeouts, completed-run handling, and reconnection behaviour meet the stated scripting contract.
6. Bundled samples remain valid and functional; loaded workflows are checked and repaired without changing their intended behaviour.
7. Existing dashboard functionality continues to work.
8. Supported release packages and installation flows deliver both the server and CLI, and documentation reflects the new default.

## Non-goals

- New workflow or administrative capabilities beyond existing MCP coverage.
- A terminal UI, Windows support, or bespoke advanced shell completion.
- CLI coverage for the dashboard’s read-only views (dashboard statistics, graph state, and layout views), authentication flows, or inbound webhook handling. Automatic workflow and instance layout retries remain in scope as retained MCP capabilities.
- Login, logout, credential storage, token management commands, full authenticated-deployment support, or edge-proxy deployment support.
- Automatic server startup, response caching, telemetry, or update checks.
- Stable table layouts or optional convenience commands beyond the stated scope.
