// Pure types and helpers, safe to import from client components.
// Mirrors AgentExecution in docs/api/openapi.yaml.
export const executionStatuses = [
  "queued",
  "awaiting_approval",
  "running",
  "succeeded",
  "failed",
  "cancelled",
] as const;

export type ExecutionStatus = (typeof executionStatuses)[number];

export type FailureReason = "runtime_lost" | "runtime_restarted";

export type Receipt = {
  status: "pending" | "sent" | "acknowledged" | "failed";
  acknowledged_at?: string | null;
};

export type Execution = {
  id: string;
  workspace_id: string;
  conversation_id: string;
  message_id: string;
  agent_id: string;
  correlation_id: string;
  status: ExecutionStatus;
  requested_by: string;
  created_at: string;
  updated_at: string;
  started_at: string | null;
  finished_at: string | null;
  receipt: Receipt | null;
  // Not on the REST response yet (the backend records it); shown when it appears.
  failure_reason?: FailureReason | null;
};

export type ExecutionEvent = {
  seq: number;
  from_status: ExecutionStatus | null;
  to_status: ExecutionStatus;
  occurred_at: string;
  reason?: FailureReason | null;
};

export type ExecutionFilters = { agent_id?: string; status?: string; cursor?: string };

const statusLabels: Record<ExecutionStatus, string> = {
  queued: "Queued",
  awaiting_approval: "Waiting for approval",
  running: "Running",
  succeeded: "Succeeded",
  failed: "Failed",
  cancelled: "Cancelled",
};

const failureLabels: Record<FailureReason, string> = {
  runtime_lost: "Runtime lost",
  runtime_restarted: "Runtime restarted",
};

export function failureLabel(reason: FailureReason | null | undefined) {
  return reason ? (failureLabels[reason] ?? null) : null;
}

export function statusLabel(status: ExecutionStatus, reason?: FailureReason | null) {
  const base = statusLabels[status] ?? status;
  const why = status === "failed" ? failureLabel(reason) : null;
  return why ? `${base}: ${why}` : base;
}

export function isExecutionEvent(type: string) {
  return type === "agent_execution.created" || type === "agent_execution.updated";
}

export function isMessageEvent(type: string) {
  return type === "message.created";
}

export function isTerminal(status: ExecutionStatus) {
  return status === "succeeded" || status === "failed" || status === "cancelled";
}

// Which buttons are worth showing for a state. The API still checks the
// caller's role and answers 403 or 404, which the page shows as an error.
export function offeredActions(status: ExecutionStatus): ("approve" | "deny" | "cancel")[] {
  if (status === "awaiting_approval") return ["approve", "deny"];
  if (status === "queued" || status === "running") return ["cancel"];
  return [];
}

const successPrefix = "Succeeded: ";

// The runtime posts one summary reply per finished run. Only a succeeded run
// carries output; the text is untrusted and is only ever rendered as text.
export function runOutputFrom(
  messages: { sender: { type: string; id: string }; content: string }[],
  agentId: string,
): string | null {
  for (const m of messages) {
    if (m.sender.type !== "agent" || m.sender.id !== agentId) continue;
    if (!m.content.startsWith(successPrefix)) continue;
    const text = m.content.slice(successPrefix.length).trim();
    if (text) return text;
  }
  return null;
}
