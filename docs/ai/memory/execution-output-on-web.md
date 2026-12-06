---
name: execution-output-on-web
description: "How the execution detail page finds a run's output text: the summary reply read through the messages API, no backend field; read before changing run output or adding an execution-to-message link"
metadata:
  type: project
  modified: 2026-12-06
---

# Execution output on the web page (WEB-006)

- **No backend change.** The page reads `GET /conversations/{id}/messages?parent_id=<execution.message_id>` and takes the first reply sent by the run's agent whose content starts with `Succeeded: ` (see [[run-summary-message]]). Authorization is the existing conversation view check; any error shows nothing.
- **Only succeeded runs show output.** Failed, cancelled, lost and held runs, and `Succeeded.` with no text, show no Output section and no error.
- **Rendered as plain text** in a `<pre>` through React text nodes: no markdown, no HTML, no links.
- **Heuristic, not a link.** Nothing ties the execution to its summary message (the key is the runtime's frame id). An agent reply to the same message that also starts with `Succeeded: ` would be picked. Add an execution id on the message only if that matters.
- The page also refreshes on `message.created` for the run's conversation while a succeeded run has no output yet, because the summary is posted after the final status report.

Related: [[agent-executions]], [[agent-posting]]
