// Pure types and helpers, safe to import from client components.
export const executionStatuses = [
  "awaiting_approval",
  "approved",
  "running",
  "succeeded",
  "failed",
  "rejected",
  "cancelled",
] as const;

export type ExecutionStatus = (typeof executionStatuses)[number];

export type Execution = {
  id: string;
  workspace_id: string;
  project_id: string | null;
  agent_id: string;
  status: ExecutionStatus;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  result: { summary?: string; error?: string } | null;
};

export type ExecutionEvent = {
  id: string;
  execution_id: string;
  seq: number;
  kind: string;
  data: Record<string, unknown>;
  occurred_at: string;
};

export type ExecutionFilters = { agent_id?: string; status?: string };

export function isExecutionEvent(type: string) {
  return type === "agent_execution.created" || type === "agent_execution.updated";
}

export function isTerminal(status: ExecutionStatus) {
  return status === "succeeded" || status === "failed" || status === "rejected" || status === "cancelled";
}
