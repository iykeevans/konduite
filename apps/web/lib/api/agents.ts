import { api } from "./client";

export type AgentStatus = "online" | "offline" | "busy";

export type Agent = {
  id: string;
  workspace_id: string;
  runtime_id: string;
  provider: string;
  name: string;
  display_name: string | null;
  description: string | null;
  version: string | null;
  capabilities: {
    supports_streaming?: boolean;
    supports_cancel?: boolean;
    supports_resume?: boolean;
    session_scope?: string;
  };
  status: AgentStatus;
  last_seen_at: string;
  last_active_at: string | null;
  created_at: string;
  updated_at: string;
};

export type Runtime = {
  id: string;
  workspace_id: string;
  owner_id: string;
  name: string;
  revoked: boolean;
  credential_last_used_at: string | null;
  created_at: string;
  updated_at: string;
};

export type AgentFilters = { provider?: string; status?: string; project_id?: string; runtime_id?: string };

// Lists show the first 100 entries; paging is left until a workspace grows
// that large.
export async function listAgents(workspaceId: string, filters: AgentFilters = {}): Promise<Agent[]> {
  const q = new URLSearchParams({ workspace_id: workspaceId, limit: "100" });
  for (const [k, v] of Object.entries(filters)) if (v) q.set(k, v);
  const res = await api<Agent[]>(`/agents?${q}`);
  if (!res.ok) throw new Error(res.error.message);
  return res.data;
}

export async function getAgent(id: string): Promise<Agent | null> {
  const res = await api<Agent>(`/agents/${encodeURIComponent(id)}`);
  if (res.ok) return res.data;
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

export async function listRuntimes(workspaceId: string): Promise<Runtime[]> {
  const res = await api<Runtime[]>(`/runtimes?workspace_id=${encodeURIComponent(workspaceId)}&limit=100`);
  if (!res.ok) throw new Error(res.error.message);
  return res.data;
}

export async function getRuntime(id: string): Promise<Runtime | null> {
  const res = await api<Runtime>(`/runtimes/${encodeURIComponent(id)}`);
  if (res.ok) return res.data;
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

export function updateAgent(id: string, input: { display_name: string; description: string }) {
  return api<Agent>(`/agents/${encodeURIComponent(id)}`, { method: "PATCH", body: input });
}

export function deleteAgent(id: string) {
  return api<null>(`/agents/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function createWsTicket() {
  return api<{ ticket: string; expires_in: number }>("/ws/tickets", { method: "POST" });
}
