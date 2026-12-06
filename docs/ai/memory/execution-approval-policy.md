---
name: execution-approval-policy
description: Who approves executions and what a queued run keeps when the workspace or runtime mode changes (decided 2026-12-06)
metadata:
  node_type: memory
  type: project
  originSessionId: 803c0c4f-5c18-471e-ac00-b0620119624c
  modified: 2026-12-06T01:01:02.291Z
---

Execution approval rules the user has settled:

- A run's effective mode is the stricter of the workspace and runtime modes.
- Approvers are the workspace owner or admin.
- `agenthub approvals` keeps acting as the registering user through the runtime credential.
- A queued run keeps the authorization it had when it was created. Flipping the workspace or runtime mode later does not change runs already queued.

**Why:** the user chose this on 2026-12-06 after the mode-flip question stayed open through the approvals work (SEC-006, #200, #213, #215). Re-evaluating queued runs on a flip would make a run's authorization depend on timing.

**How to apply:** do not add logic that re-checks or re-gates queued runs when a mode changes. A change that does this is a policy change and needs the user's sign-off. See [[workspace-authorization]] for the role matrices.
