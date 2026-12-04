import { api } from "./client";

export type Agent = {
  id: string;
  provider: string;
  name: string;
  display_name: string | null;
  description: string | null;
  status: "online" | "offline" | "busy";
  last_seen_at: string;
};

export type Conversation = {
  id: string;
  title: string;
  last_seq: number;
  created_at: string;
  updated_at: string;
};

export type Task = {
  id: string;
  title: string;
  description: string;
  status: "todo" | "in_progress" | "done" | "cancelled";
  created_at: string;
  updated_at: string;
};

export type Blocker = {
  id: string;
  title: string;
  description: string;
  status: "open" | "resolved";
  resolution: string;
  created_at: string;
  resolved_at: string | null;
};

export type Decision = {
  id: string;
  title: string;
  description: string;
  status: string;
  outcome: string;
  created_at: string;
  resolved_at: string | null;
};

export type ActivityItem = {
  id: string;
  kind: string;
  occurred_at: string;
  actor: { type: string; id: string };
  resource: { type: string; id: string };
};

// Each list shows the first 100 rows; paging is left until a project has
// that many.
async function list<T>(path: string): Promise<T[]> {
  const res = await api<T[]>(path);
  if (!res.ok) throw new Error(res.error.message);
  return res.data;
}

const enc = encodeURIComponent;
const project = (id: string) => `/projects/${enc(id)}`;

export function listAgents(workspaceId: string, projectId: string) {
  return list<Agent>(`/agents?workspace_id=${enc(workspaceId)}&project_id=${enc(projectId)}&limit=100`);
}

export function listConversations(workspaceId: string, projectId: string) {
  return list<Conversation>(`/conversations?workspace_id=${enc(workspaceId)}&project_id=${enc(projectId)}&limit=100`);
}

export const listTasks = (projectId: string) => list<Task>(`${project(projectId)}/tasks?limit=100`);
export const listBlockers = (projectId: string) => list<Blocker>(`${project(projectId)}/blockers?limit=100`);
export const listDecisions = (projectId: string) => list<Decision>(`${project(projectId)}/decisions?limit=100`);
export const listActivity = (projectId: string) => list<ActivityItem>(`${project(projectId)}/activity?limit=100`);

export function issueWsTicket() {
  return api<{ ticket: string; expires_in: number }>("/ws/tickets", { method: "POST" });
}
