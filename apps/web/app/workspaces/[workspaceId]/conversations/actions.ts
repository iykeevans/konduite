"use server";

import { refresh } from "next/cache";
import { redirect } from "next/navigation";
import {
  addParticipant,
  createConversation,
  createDecisionFromMessage,
  createTaskFromMessage,
  listMessages,
  postMessage,
  raiseBlockerFromMessage,
  type Message,
  type MessagePage,
} from "@/lib/api/conversations";

export type CreateConversationState = { error?: string; fields?: Record<string, string> };

export async function createConversationAction(
  workspaceId: string,
  _: CreateConversationState,
  form: FormData,
): Promise<CreateConversationState> {
  const res = await createConversation({ workspace_id: workspaceId, title: String(form.get("title") ?? "") });
  if (!res.ok) return { error: res.error.message, fields: res.error.details?.fields };
  redirect(`/workspaces/${encodeURIComponent(workspaceId)}/conversations/${encodeURIComponent(res.data.id)}`);
}

export type SendResult = { ok: true; message: Message } | { ok: false; error: string };

// The caller keeps the same key across retries of one message so a lost
// response cannot post it twice.
export async function sendMessageAction(
  conversationId: string,
  idempotencyKey: string,
  content: string,
  parentId: string | null,
): Promise<SendResult> {
  const res = await postMessage(conversationId, idempotencyKey, {
    content,
    ...(parentId ? { parent_id: parentId } : {}),
  });
  if (!res.ok) return { ok: false, error: res.error.message };
  return { ok: true, message: res.data };
}

export type LoadResult = ({ ok: true } & MessagePage) | { ok: false; error: string };

export async function loadMessagesAction(
  conversationId: string,
  from: { cursor?: string | null; afterSeq?: number },
): Promise<LoadResult> {
  try {
    return { ok: true, ...(await listMessages(conversationId, from)) };
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : "could not load messages" };
  }
}

export type PromoteKind = "task" | "blocker" | "decision";
export type PromoteResult = { ok: true } | { ok: false; error: string };

// The API checks that the caller may write to the project.
export async function promoteMessageAction(
  kind: PromoteKind,
  projectId: string,
  conversationId: string,
  title: string,
  description: string,
): Promise<PromoteResult> {
  const res =
    kind === "task"
      ? await createTaskFromMessage(projectId, conversationId, title, description)
      : kind === "blocker"
        ? await raiseBlockerFromMessage(projectId, conversationId, title, description)
        : await createDecisionFromMessage(projectId, title, description);
  return res.ok ? { ok: true } : { ok: false, error: res.error.message };
}

export type AddAgentState = { error?: string };

export async function addAgentAction(conversationId: string, _: AddAgentState, form: FormData): Promise<AddAgentState> {
  const agentId = String(form.get("agent_id") ?? "");
  if (!agentId) return { error: "Choose an agent" };
  const res = await addParticipant(conversationId, { type: "agent", id: agentId });
  if (!res.ok) return { error: res.error.message };
  refresh();
  return {};
}
