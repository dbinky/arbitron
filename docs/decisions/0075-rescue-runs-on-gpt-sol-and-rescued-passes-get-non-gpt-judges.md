# 0075: Rescue runs on GPT Sol, and rescued passes get judges outside GPT

- **Source:** DR-029, question 1 (answered 1A, 2026-12-14, the owner's direction relayed by the method session)
- **Status:** Accepted
- **Applies to:** the ARB-* rescue steps (fix, reproduction, doer, fixer and run rescues), every ARB judge node that is GPT today, the tamper records

## Decision

Rescue after two strikes runs on GPT Sol through pi, on a new profile `ARB-rescue-sol` (the subscription route, high effort, the same tools as `ARB-rescue-sonnet`). A rescued pass is authored by GPT, so every judge node that is GPT today (ARB-fix review and tamper judge, ARB-slice critic and tamper judge, ARB-review GPT review and tamper judge, ARB-docfix judge) sends a rescued pass to a judge outside GPT: Claude, or DeepSeek where the doer is not DeepSeek. The tamper record carries the rescuer's family, so a GPT judge on a GPT-rescued pass is void.

## Consequences

A rescued pass gets a full two-family panel, where a Claude rescue left only GPT and stopped for the owner. Claude use for rescue moves to the GPT subscription. The routing change is a workflow and script slice at the highest risk tier; until it lands, the rescue nodes stay on `ARB-rescue-sonnet` and nothing uses `ARB-rescue-sol`.
