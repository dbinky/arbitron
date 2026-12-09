# Paired Reviews — arb CLI (integration seams)

Only independently built behaviours sharing state, a wire contract or ordering remain here, with an observable failure that isolated tests can miss. One row covers both directions. All other checks stay in the owning area. **6 seams; 12 × 2 + 6 = 30 minimum passes, within budget 175.**

## Paired Integration Reviews

| # | Paired Review | Seam | Risk | Status |
|---|---|---|---|---|
| 1 | Area 1 interactive turns ↔ Area 4 instance lifecycle | SHARED: run context/state and pending turn rows; server turn work ee0325ee and 3483236a meets lifecycle entry changes 0518a034. The turn runner assumes accepted cancellation reaches its context; lifecycle assumes a detached turn cannot revive a terminal run. TRACE: accept a turn → engine cancel or pause while domain/engine/interactive_turns.go:runAcceptedTurn runs → detachedTurnContext and interruptedCause → failTurn → GET turn and arb readTurn; separately try EndSession/AbandonSession, which conversation.go guards with a conflict while a turn is active. BREAK: accepted cancellation leaves a pending turn until restart, or a late completion mutates a cancelled run; a refused intervention must not be mistaken for successful cancellation. | high | [x] |
| 2 | Area 5 workflow administration ↔ Area 6 scoped content and arrangement | SHARED: workflow identity, scope/name and saved revision used by files and retained layout; administration route work 2ddbc50e meets exact-scope 5227992d/78603459 and canonical-read 59248cd4. Mutations assume readers follow the new identity; readers assume old-scope authorization and layout keys were updated together. TRACE: create private workflow with files/layout → rename, transfer or publish → REST canonical GET/file reads with workflowScope in old/new scopes, then effective reads through MCP/arb → WorkflowReadService.Read. BREAK: new scope serves another workflow’s arrangement or 404s, or old scope leaks moved private content to a formerly authorized caller. | high | [x] |
| 3 | Area 10 instance watch ↔ Area 4 instance lifecycle states | SHARED: run-state vocabulary and root/child identity in snapshots/events; watch f5ce8f3d meets instance projections/tools 0518a034 and existing engine state production. Watch assumes canonical terminal states; lifecycle assumes paused/waiting states remain live. TRACE: trigger → watch with/without subtree → completed, failed, cancelled, paused and waiting states → stream frame and snapshot reconciliation → reconnect.go:isTerminalRunState and instance_watch.go:runOutcome. BREAK: failure/cancel exits 0, waiting exits early, a child ends the root watch, or a terminal state is unknown and the watch never ends. | med | [x] |
| 4 | Area 11 migration scan ↔ Area 2 MCP contract convergence | SHARED: historical tool names, response fields and error envelopes represented by compat_rules.json/removed_tools.json; MCP producer changes 0518a034, a7ae2ffa, 97f2632f, 60c8d451 and fb67ef7a are independent of scanner e4aa3d01/ce73e645. Scanner assumes the inventory covers the actual changes; MCP rollout assumes old consumers can be identified. TRACE: enumerate changed MCP results and removed registrations through Area 2’s inventory/shape checks and the resource checks in Areas 1, 3–6, 8–9 → match each to a rule → plant old references in workflows/@lib → run production check-refs, including unscanned metadata for wildcard envelopes. BREAK: an independently changed tool/field lacks a rule or is interpreted wrongly, so a broken old consumer has neither a finding nor an explicit coverage limitation while the scan reports clean. | med | [x] |
| 5 | Area 11 check-refs ↔ Area 6 exact workflow and library reads | SHARED: paged workflow summaries and exact file-read contract; scanner e4aa3d01/ce73e645 consumes independent exact-scope 5227992d/78603459 and canonical-read 59248cd4. Scanner assumes each summary’s scope is addressable; readers assume workflowScope selects workflow copies and scope selects @lib. TRACE: seed shadowing private/shared workflows and library files → checkRefs.listWorkflows → scanWorkflow with workflowScope → scanLibrary with scope → canonical result=json readFile content → findings and completeness metadata. BREAK: shared content is skipped or private content scanned twice because the wrong selector/fallback is used, yet the scan reports complete and clean. | med | [x] |
| 6 | Area 4 typed trigger inputs ↔ Area 6 manifest number handling | SHARED: manifest input types/defaults and JSON numbers accepted by the engine; input builders 107e8d8c/0518a034 meet manifest float64 repair 55b5fb71. Trigger assumes decoded manifest numbers support validation; manifest reads must preserve canonical numeric lexemes without changing the engine’s runtime types. TRACE: persist a workflow with integer/number declarations and defaults → trigger with arb --inputs-json, string --input overrides, MCP variables and REST objects → engine validation and stored variables → canonical workflow read. BREAK: a numeric input/default is rejected or coerced to a string on one transport while another succeeds; numeric JSON spelling alone (3 versus 3.0) is not proof of a type change. | med | [x] |

## No seam

### Inside one behaviour

1. Seeded row 1, turn server ↔ arb send: merged into Area 1; receipt production and exact-turn consumption must be read together to judge the result fed.
2. Seeded row 3, instance visibility ↔ classifier: Area 4’s private/not-found and public/forbidden error path, not an independent behaviour; explicit failure checks retain all three transports.
3. Seeded row 4, secret inputs ↔ error envelope: merged into Area 2; runner.run, Emit, Fail and the redacting writers are the same input/output path.
4. Seeded row 7, request rendering ↔ registry: registry/binding tables have no runtime sink of their own; Area 2 now checks actual rendered URLs through the router.
5. Rule loading ↔ compatibility table: internal to Area 11; the independently changed MCP producer contract remains paired row 4 (seeded row 8).
6. Turn store ↔ MCP interactive_send_message: second entry of Area 1 through SendMessageSync.
7. Turn failure codes ↔ websocket errors ↔ classifier: ClassifyTurnFailure and interactive_errors.go project Area 1’s outcome.
8. ARB_TOKEN redaction ↔ token transport: Area 2 registers the token before output; Area 7 checks destination, URL normalization and transport security, with no separate independently changed token protocol.
9. Settings read redaction ↔ write guard: Area 3 checks the marker contract and write-back in the same service path.
10. Connection read redaction ↔ update write-back: Area 3 failure lens and G-1.
11. Settings redaction ↔ dashboard save: dashboard Settings.tsx is a folded entry in Area 3.
12. Dismissal-aware query ↔ REST/MCP instance lists: one InstanceListQuery producer/consumer path in Area 4.
13. Group composite ↔ group routes: Area 5 traces runWorkflowGroupGet and its bindings.
14. install-lib.sh ↔ library write: folded entry in Area 6, including its real-server e2e.
15. Canonical result=json ↔ legacy dashboard response: Area 6 checks both result selectors and projections.
16. Exit codes 7/8 ↔ turn/watch: their outcome mapping is already owned by Areas 1 and 10; generic HTTP failures are Area 2.
17. Health version ↔ buildinfo projection: Area 7 checks the served metadata; Area 12 checks stamping at build/install.
18. SystemAdmin ↔ queue admission caps: Area 8 cannot be judged fed without QueueCapsStore, manager admission and cap-raise evaluation.
19. MCP QueueCaps fallback ↔ shared SystemAdmin store: Area 8 root wiring and G-2.
20. validateTable ↔ parity rows and router inventory: tables/guards are folded into Area 2’s request path.
21. Instance watch ↔ system watch reconnect: both paths already share reconnectStream within Area 10.
22. Interactive send ↔ watch reconnect helper: same reconnectStream implementation, not two independently built protocols; Areas 1 and 10 check their own wait/interrupt sub-paths.
23. Release notes ↔ compatibility rules: folded into Area 11 with release_notes_test.go.
24. Import boundary ↔ apidto/buildinfo: guard evidence in Area 2, no separate feature entry or sink.
25. Embedded dashboard bundle ↔ Settings.tsx: Area 12’s artifact check retains the Area 3 save change.
26. Documented commands ↔ command inventory: named documentation checks in Area 2.
27. Samples ↔ production scanner rules: sample fixture and rollout checks in Area 11.
28. Queue caps ↔ instance queue positions: Area 8 includes positions.go and its shared manager/store; no independently changed position contract.
29. Provider rows ↔ generic command core: resource-specific service checks are Area 3; request building is Area 2, not an extra pass per ordinary table row.

### No qualifying independent contract or observable break

1. Seeded row 5, handshake ↔ release stamps: `adapter/arbcli/handshake.go:RunContext.Handshake` compares apiVersion with MinAPIVersion, never parses or compares buildinfo.Version. The claimed stamp-induced refusal/bypass cannot occur. Stamping/paired installation remains Area 12; API compatibility remains Area 7.
2. Teams run-notification config ↔ model-announcement webhook settings: distinct pre-existing stores, no shared changed state.
3. Notifications ↔ system watch: notification events already use the bus, but this branch changes record/result projections rather than an independently changed event contract; stream visibility stays in Area 10.
4. Secret inputs ↔ check-refs: scanner takes no secret input; common runner redaction is already Area 2.
5. Workflow administration ↔ check-refs: scanner uses read routes; move/read consistency is paired row 2 and exact scan coverage is paired row 5, with no additional direct admin/scanner contract.
6. Schedules/users/tokens ↔ instance control: existing run-now trigger path is unchanged at this boundary; no newly independent contract identified.
7. Interactive send ↔ check-refs: no shared feature state or ordering.
8. Distribution ↔ documentation: install guidance is folded into Area 12 and command examples into Area 2; documentation is not a separate runtime behaviour.

### Missing-seam audit

No changes needed: traced composition-root injection, queue admission, typed inputs, scoped filesystem/layout reads, stream transport reuse and token/notification paths. The six retained pairs cover the independently changed contracts found; other hops are recorded above. No reversed rows and no budget deferrals.
