import { api } from "./client";

export type AgentStatus = "online" | "offline" | "busy";

export type Agent = {
  id: string;
  runtime_id: string;
  provider: string;
  name: string;
  display_name: string | null;
  status: AgentStatus;
  last_active_at: string | null;
};

export type Runtime = {
  id: string;
  name: string;
  revoked: boolean;
  credential_last_used_at: string | null;
};

export type Conversation = {
  id: string;
  project_id: string | null;
  title: string;
  last_seq: number;
  updated_at: string;
};

export type Message = {
  id: string;
  conversation_id: string;
  sequence_number: number;
  sender: { type: "user" | "agent" | "runtime"; id: string };
  message_type: "text" | "task" | "system";
  content: string;
  created_at: string;
};

export type Blocker = {
  id: string;
  project_id: string;
  title: string;
  status: "open" | "resolved";
  created_at: string;
};

async function list<T>(path: string): Promise<T[]> {
  const res = await api<T[]>(path);
  if (res.ok) return res.data;
  throw new Error(res.error.message);
}

const enc = encodeURIComponent;

export const listAgents = (workspaceId: string) => list<Agent>(`/agents?workspace_id=${enc(workspaceId)}&limit=100`);

export const listRuntimes = (workspaceId: string) =>
  list<Runtime>(`/runtimes?workspace_id=${enc(workspaceId)}&limit=100`);

export const listRecentConversations = (workspaceId: string, limit: number) =>
  list<Conversation>(`/conversations?workspace_id=${enc(workspaceId)}&limit=${limit}`);

// Messages come oldest first; last_seq lets us ask for just the tail.
export const listLatestMessages = (c: Conversation, count: number) =>
  list<Message>(`/conversations/${enc(c.id)}/messages?after_seq=${Math.max(0, c.last_seq - count)}&limit=${count}`);

export const listOpenBlockers = (projectId: string) =>
  list<Blocker>(`/projects/${enc(projectId)}/blockers?status=open&limit=100`);

export async function issueWsTicket(): Promise<{ ticket: string; expires_in: number } | null> {
  const res = await api<{ ticket: string; expires_in: number }>("/ws/tickets", { method: "POST" });
  return res.ok ? res.data : null;
}
