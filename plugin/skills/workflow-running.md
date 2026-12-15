---
name: workflow-running
description: Trigger, monitor, and participate in Arbitron workflows from Claude Code
---

# Workflow Running

## When to use

Use this skill when the user wants to:

- Run a workflow
- Monitor a running workflow instance
- Participate in an interactive step (chat with an LLM node)
- Manage a workflow instance (pause, cancel, retry, rerun, change priority)
- Reconnect to a workflow from a previous session

## Using `arb` (recommended)

Use the `arb` command-line client by default. It prints the same JSON as the
REST API, writes errors as one JSON object on stderr, and exits with a
documented code: `0` success, `1` unexpected error, `2` usage, `3` not found,
`4` not authorized, `5` rejected or conflict, `6` server unreachable or
failing, `7` watched run failed or was cancelled, `8` timeout, `130`
interrupted (the run keeps going). `arb commands --json` lists every command
and the MCP tool it corresponds to.

If `arb` is not available but the Arbitron MCP server is connected, use the MCP
tool in the same row. It returns the same JSON, and its errors are
`{"error":{"code":…,"message":…}}` with the same codes. MCP has no event
streaming tools; live observation is `arb` only.

## Commands

### Discovery

| Task                              | `arb` command              | MCP tool        |
| --------------------------------- | -------------------------- | --------------- |
| Find workflows                    | `arb workflow list`        | `workflow_list` |
| Read definition and input schema  | `arb workflow get <name>`  | `workflow_get`  |

### Trigger

| Task                 | `arb` command                                                                 | MCP tool           |
| -------------------- | ----------------------------------------------------------------------------- | ------------------ |
| Start a new instance | `arb instance trigger <workflow> --input key=value` (repeatable), `--inputs-json @inputs.json` for typed values, `--priority high`, `--quiet` to print only the id | `instance_trigger` |

### Status and observation

| Task                                  | `arb` command                       | MCP tool        |
| ------------------------------------- | ----------------------------------- | --------------- |
| Current state of one instance         | `arb instance get <instance-id>`    | `instance_get`  |
| List instances                        | `arb instance list`                 | `instance_list` |
| Follow an instance until it finishes  | `arb instance watch <instance-id>`  | none            |
| Follow every event you can see        | `arb system watch`                  | none            |

`arb instance watch` prints one JSON event per line and exits when the run
ends: `0` completed, `7` failed or cancelled. `--subtree` includes spawned
child runs; `--timeout` bounds the wait (exit `8`). Stopping it never affects
the run.

### Interactive

| Task                                         | `arb` command                                      | MCP tool                      |
| -------------------------------------------- | -------------------------------------------------- | ----------------------------- |
| Send the user's message and wait for the reply | `arb interactive send <instance-id> "<message>"` | `interactive_send_message`    |
| Load the conversation                         | `arb interactive history <instance-id>`          | `interactive_get_history`     |
| End an interactive session early              | `arb interactive end <instance-id>`              | `interactive_end_session`     |
| Abandon a parallel-group conflict resolution  | `arb interactive abandon <instance-id>`          | `interactive_abandon_session` |

The message is the second argument, or `--file <path>` (`--file -` for stdin)
for longer text. `--no-wait` returns as soon as the server accepts the message.

### Management

| Task                           | `arb` command                                 | MCP tool                |
| ------------------------------ | --------------------------------------------- | ----------------------- |
| Pause a running instance       | `arb instance pause <instance-id>`            | `instance_pause`        |
| Resume a paused instance       | `arb instance resume <instance-id>`           | `instance_resume`       |
| Cancel an instance             | `arb instance cancel <instance-id>`           | `instance_cancel`       |
| Retry with changed inputs      | `arb instance retry <instance-id>`            | `instance_retry`        |
| Fresh run with the same inputs | `arb instance rerun <instance-id>`            | `instance_rerun`        |
| Change priority                | `arb instance set-priority <instance-id> --priority <level>` (`high`, `normal` or `low`) | `instance_set_priority` |

### Inspection

| Task                              | `arb` command                                  | MCP tool            |
| --------------------------------- | ---------------------------------------------- | ------------------- |
| Execution trace                   | `arb trace get <instance-id>`                  | `trace_get`         |
| Detailed output of one node       | `arb trace get-node <instance-id> <node-id>`   | `trace_get_node`    |
| Current variable values           | `arb variables get <instance-id>`              | `variables_get`     |
| How variables changed             | `arb variables history <instance-id>`          | `variables_history` |

### Notifications

| Task                        | `arb` command                     | MCP tool                    |
| --------------------------- | --------------------------------- | --------------------------- |
| List notifications          | `arb notification list`           | `notification_list`         |
| Count unread notifications  | `arb notification unread-count`   | `notification_unread_count` |

## Triggering flow

1. **Identify the workflow.** The user names the workflow they want to run, or
   run `arb workflow list` to browse available workflows.

2. **Load the input schema.** Run `arb workflow get <name>` to retrieve the
   definition and input schema. Present each input with its name, type,
   whether it is required or optional, and any configured default.

3. **Prompt for inputs.** Ask the user for values. Validate types before
   submitting (e.g., confirm a number field receives a number). Use defaults
   where the user does not override.

4. **Ask about priority.** Default is Normal. Offer High or Low if the user
   wants to adjust.

5. **Trigger.** Run `arb instance trigger <workflow>` with the inputs and
   priority (`--quiet` prints just the instance id).

6. **Report and transition.** Tell the user the instance ID and its initial
   state, then transition into monitoring.

## Adaptive monitoring flow

After triggering (or when the user asks to watch a running instance):

1. **Watch.** Run `arb instance watch <instance-id>`. Each output line is one
   JSON event.

2. **Attached mode.** Summarize node progress concisely as events arrive. For
   example: "Node 'fetch-data' completed in 2.3s. Starting 'transform'..." Do
   not dump raw event payloads.

3. **Detach trigger.** Stop watching when:
   - The instance enters a waiting state (e.g., waiting for an external
     callback or a scheduled delay)
   - There is an extended gap between node completions with no user interaction

   Tell the user: "The workflow is waiting on [X]. I'll notify you when
   something needs attention." Stopping the watch does not affect the run.

4. **Detached mode.** The user is free to do other work. To notice anything
   that needs attention, run `arb system watch`, which prints every event you
   can see (including `notification.created`) until interrupted, or check
   `arb notification list` later.

5. **Re-attach.** When the user asks about the workflow again, run
   `arb instance get <instance-id>` for a quick status check, or run
   `arb instance watch <instance-id>` again to resume following it. A run that
   already finished is reported immediately.

## Interactive participation flow

When a workflow reaches an interactive step (seen as a `notification.created`
event with type `needs_interaction`, or an `interactive.message` event, in a
watch):

1. **Load history.** Run `arb interactive history <instance-id>` to retrieve
   any prior messages in the session.

2. **Present the opening message.** Show the LLM node's first message to the
   user clearly.

3. **Relay user responses.** When the user replies, send their message with
   `arb interactive send <instance-id> "<message>"`. It waits for the turn to finish and
   prints the completed turn: `reply` holds the assistant's message;
   `sessionCompleted` is `true` when the step has finished, with the node's
   result in `output`.

4. **Handle refusals.** Exit `5` means another message for this instance is
   still being answered, or the instance is not waiting on an interactive step;
   check `arb instance get <instance-id>` before retrying. Exit `8` means the
   wait timed out; the turn keeps running on the server, so read
   `arb interactive history <instance-id>` before sending again.

5. **Repeat** until a reply reports `sessionCompleted: true`.

6. **Early exit.** The user can end the interactive session at any time by
   asking to stop. Run `arb interactive end <instance-id>`.

7. **Resume monitoring.** Report the interactive outcome and return to the
   monitoring flow.

## Reconnection flow

When a user asks about a workflow in a new session:

1. **Find the instance.** Run `arb instance get <instance-id>` with a known ID,
   or `arb instance list` to search by workflow name or state.

2. **Present current state.** Summarize where the instance is: which node is
   active, whether it is running, paused, waiting, or completed.

3. **Interactive check.** If the instance is in an interactive step, load
   history with `arb interactive history <instance-id>` and offer to continue
   the conversation.

4. **Monitoring check.** If the user wants to watch progress, run
   `arb instance watch <instance-id>`.

## Instance management

Map natural language to management commands:

| User says                        | Action                                                                        |
| -------------------------------- | ----------------------------------------------------------------------------- |
| "Pause my workflow"              | `arb instance pause <instance-id>`                                            |
| "Resume it"                      | `arb instance resume <instance-id>`                                           |
| "Cancel it"                      | `arb instance cancel <instance-id>`                                           |
| "Retry with different inputs"    | Show current variables, ask which to change, run `arb instance retry <instance-id>` |
| "Run it again"                   | `arb instance rerun <instance-id>`                                            |
| "Change priority"                | `arb instance set-priority <instance-id> --priority <level>`                  |
| "What happened?"                 | `arb trace get <instance-id>`                                                 |
| "Show node output"               | `arb trace get-node <instance-id> <node-id>`                                  |
| "Current variables?"             | `arb variables get <instance-id>`                                             |
| "How did variables change?"      | `arb variables history <instance-id>`                                         |

## Behavioral guidelines

- **Summarize events concisely.** Report node transitions, timing, and outcomes
  in brief sentences. Never dump raw JSON or full event payloads.
- **Explain detachment.** When you stop watching, tell the user why (what the
  workflow is waiting on) and how to check back ("ask me about the workflow
  anytime").
- **Stay out of the way during interactive sessions.** Relay messages between
  the user and the LLM node without adding commentary unless the user asks for
  help.
- **Lead with what matters after reconnection.** When resuming a workflow in a
  new session, start with what needs the user's attention right now: errors,
  interactive steps waiting for input, or completion status.
- **Quick status means quick status.** When a user asks "How's my workflow?",
  give a brief state summary. Do not produce a full execution trace unless they
  ask for one.
