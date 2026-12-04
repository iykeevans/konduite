import { api } from "./client";

// Expected contract: ADP-006 has not shipped, so none of these endpoints exist
// on the backend yet. Shapes follow ADR-009 (approval-first state machine) and
// the API envelope conventions. Adjust here when the real contract lands.
//
//   GET /api/v1/workspaces/{workspaceId}/executions?agent_id=&status=&limit=
//   GET /api/v1/executions/{id}
//   GET /api/v1/executions/{id}/events?limit=
import type { Execution, ExecutionEvent, ExecutionFilters } from "./execution-types";

export { executionStatuses, type ExecutionFilters } from "./execution-types";
export type AgentOption = { id: string; label: string };

type Agent = { id: string; name: string; display_name: string | null; provider: string };

// A 404 or 501 means the executions API is not available (not built yet, or
// the caller cannot see the workspace); the page then shows its empty state.
export async function listExecutions(
  workspaceId: string,
  filters: ExecutionFilters,
): Promise<{ executions: Execution[]; available: boolean }> {
  const qs = new URLSearchParams({ limit: "50" });
  if (filters.agent_id) qs.set("agent_id", filters.agent_id);
  if (filters.status) qs.set("status", filters.status);
  const res = await api<Execution[]>(`/workspaces/${encodeURIComponent(workspaceId)}/executions?${qs}`);
  if (res.ok) return { executions: res.data, available: true };
  if (res.status === 404 || res.status === 501) return { executions: [], available: false };
  throw new Error(res.error.message);
}

export async function getExecution(id: string): Promise<Execution | null> {
  const res = await api<Execution>(`/executions/${encodeURIComponent(id)}`);
  if (res.ok) return res.data;
  if (res.status === 404 || res.status === 501) return null;
  throw new Error(res.error.message);
}

export async function listExecutionEvents(id: string): Promise<ExecutionEvent[]> {
  const res = await api<ExecutionEvent[]>(`/executions/${encodeURIComponent(id)}/events?limit=500`);
  if (res.ok) return res.data;
  if (res.status === 404 || res.status === 501) return [];
  throw new Error(res.error.message);
}

export async function listAgentOptions(workspaceId: string): Promise<AgentOption[]> {
  const res = await api<Agent[]>(`/agents?workspace_id=${encodeURIComponent(workspaceId)}&limit=100`);
  if (!res.ok) return [];
  return res.data.map((a) => ({ id: a.id, label: `${a.display_name ?? a.name} (${a.provider})` }));
}
