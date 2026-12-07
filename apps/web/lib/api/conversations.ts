import { api } from "./client";

export type Conversation = {
  id: string;
  workspace_id: string;
  project_id: string | null;
  title: string;
  created_by: string;
  last_seq: number;
  created_at: string;
  updated_at: string;
  participants?: { type: "user" | "agent" | "runtime"; id: string; joined_at: string }[];
};

export type Message = {
  id: string;
  conversation_id: string;
  sequence_number: number;
  sender: { type: "user" | "agent" | "runtime"; id: string };
  idempotency_key: string;
  parent_id: string | null;
  message_type: "text" | "task" | "system";
  content: string;
  metadata: Record<string, unknown> | null;
  created_at: string;
};

export type MessagePage = { items: Message[]; nextCursor: string | null };

export async function listConversations(workspaceId: string): Promise<Conversation[] | null> {
  const res = await api<Conversation[]>(`/conversations?workspace_id=${encodeURIComponent(workspaceId)}&limit=100`);
  if (res.ok) return res.data;
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

export async function getConversation(id: string): Promise<Conversation | null> {
  const res = await api<Conversation>(`/conversations/${encodeURIComponent(id)}`);
  if (res.ok) return res.data;
  if (res.status === 404) return null;
  throw new Error(res.error.message);
}

export function createConversation(input: { workspace_id: string; project_id?: string; title: string }) {
  return api<Conversation>("/conversations", { method: "POST", body: input });
}

// Pages by the opaque cursor when the caller has one, else by sequence number
// (the documented way to resume after the last message seen).
export async function listMessages(
  conversationId: string,
  from: { cursor?: string | null; afterSeq?: number },
): Promise<MessagePage> {
  const q = new URLSearchParams({ limit: "100" });
  if (from.cursor) q.set("cursor", from.cursor);
  else if (from.afterSeq) q.set("after_seq", String(from.afterSeq));
  const res = await api<Message[]>(`/conversations/${encodeURIComponent(conversationId)}/messages?${q}`);
  if (!res.ok) throw new Error(res.error.message);
  return { items: res.data, nextCursor: res.meta?.has_more ? (res.meta.next_cursor ?? null) : null };
}

export function postMessage(
  conversationId: string,
  idempotencyKey: string,
  input: { content: string; parent_id?: string },
) {
  return api<Message>(`/conversations/${encodeURIComponent(conversationId)}/messages`, {
    method: "POST",
    body: input,
    headers: { "Idempotency-Key": idempotencyKey },
  });
}

export function addParticipant(conversationId: string, input: { type: "user" | "agent"; id: string }) {
  return api<{ type: string; id: string; joined_at: string }>(
    `/conversations/${encodeURIComponent(conversationId)}/participants`,
    { method: "POST", body: input },
  );
}

export function createTaskFromMessage(projectId: string, conversationId: string, title: string, description: string) {
  return api<{ id: string }>(`/projects/${encodeURIComponent(projectId)}/tasks`, {
    method: "POST",
    body: { title, description, conversation_id: conversationId },
  });
}

export function raiseBlockerFromMessage(projectId: string, conversationId: string, title: string, description: string) {
  return api<{ id: string }>(`/projects/${encodeURIComponent(projectId)}/blockers`, {
    method: "POST",
    body: { title, description, conversation_id: conversationId },
  });
}

export function createDecisionFromMessage(projectId: string, title: string, description: string) {
  return api<{ id: string }>(`/projects/${encodeURIComponent(projectId)}/decisions`, {
    method: "POST",
    body: { title, description },
  });
}
