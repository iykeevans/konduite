import { api, type ApiResult } from "./client";
import type { Execution, ExecutionEvent, ExecutionFilters } from "./execution-types";

export { executionStatuses, type ExecutionFilters } from "./execution-types";
export type AgentOption = { id: string; label: string };

type Agent = { id: string; name: string; display_name: string | null; provider: string };

const eventPageSize = 200; // the API maximum
const maxEventPages = 25;

// null means the workspace is not visible to the caller (404).
export async function listExecutions(
  workspaceId: string,
  filters: ExecutionFilters,
): Promise<{ executions: Execution[]; nextCursor: string | null } | null> {
  const qs = new URLSearchParams({ limit: "50" });
  if (filters.agent_id) qs.set("agent_id", filters.agent_id);
  if (filters.status) qs.set("status", filters.status);
  if (filters.cursor) qs.set("cursor", filters.cursor);
  const res = await api<Execution[]>(`/workspaces/${encodeURIComponent(workspaceId)}/executions?${qs}`);
  if (res.ok) return { executions: res.data, nextCursor: res.meta?.has_more ? (res.meta.next_cursor ?? null) : null };
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

export async function getExecution(id: string): Promise<Execution | null> {
  const res = await api<Execution>(`/executions/${encodeURIComponent(id)}`);
  if (res.ok) return res.data;
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

type EventPage = { items: ExecutionEvent[]; next_after_seq: number | null };

// Follows next_after_seq until the API returns null, or stops after maxPages
// pages and reports truncated so the page can say the history is cut short.
export async function collectEvents(
  fetchPage: (afterSeq: number) => Promise<EventPage>,
  maxPages = maxEventPages,
): Promise<{ events: ExecutionEvent[]; truncated: boolean }> {
  const events: ExecutionEvent[] = [];
  let after = 0;
  for (let page = 0; page < maxPages; page++) {
    const { items, next_after_seq } = await fetchPage(after);
    events.push(...items);
    if (next_after_seq === null) return { events, truncated: false };
    after = next_after_seq;
  }
  return { events, truncated: true };
}

export async function listExecutionEvents(id: string): Promise<{ events: ExecutionEvent[]; truncated: boolean }> {
  return collectEvents(async (afterSeq) => {
    const res = await api<EventPage>(
      `/executions/${encodeURIComponent(id)}/events?limit=${eventPageSize}&after_seq=${afterSeq}`,
    );
    if (res.ok) return res.data;
    if (res.status === 404) return { items: [], next_after_seq: null };
    throw new Error(res.error.message);
  });
}

export type ExecutionAction = "approve" | "deny" | "cancel";

export function runExecutionAction(id: string, action: ExecutionAction): Promise<ApiResult<Execution>> {
  return api<Execution>(`/executions/${encodeURIComponent(id)}/${action}`, { method: "POST" });
}

export async function listAgentOptions(workspaceId: string): Promise<AgentOption[]> {
  const res = await api<Agent[]>(`/agents?workspace_id=${encodeURIComponent(workspaceId)}&limit=100`);
  if (!res.ok) return [];
  return res.data.map((a) => ({ id: a.id, label: `${a.display_name ?? a.name} (${a.provider})` }));
}
