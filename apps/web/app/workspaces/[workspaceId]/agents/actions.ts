"use server";

import { refresh } from "next/cache";
import { redirect } from "next/navigation";
import { deleteAgent, updateAgent } from "@/lib/api/agents";

export type FormState = { error?: string; fields?: Record<string, string>; saved?: boolean };

export async function updateAgentAction(agentId: string, _: FormState, form: FormData): Promise<FormState> {
  const res = await updateAgent(agentId, {
    display_name: String(form.get("display_name") ?? ""),
    description: String(form.get("description") ?? ""),
  });
  if (!res.ok) return { error: res.error.message, fields: res.error.details?.fields };
  refresh();
  return { saved: true };
}

export async function deleteAgentAction(workspaceId: string, agentId: string): Promise<FormState> {
  const res = await deleteAgent(agentId);
  if (!res.ok) return { error: res.error.message };
  redirect(`/workspaces/${encodeURIComponent(workspaceId)}/agents`);
}
