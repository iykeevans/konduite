"use server";

import { refresh } from "next/cache";
import { runExecutionAction, type ExecutionAction } from "@/lib/api/executions";

export type ActionState = { error?: string };

// The API decides who may do this; a 403 or 404 comes back as its message.
export async function executionAction(executionId: string, action: ExecutionAction): Promise<ActionState> {
  if (action !== "approve" && action !== "deny" && action !== "cancel") return { error: "Unknown action." };
  const res = await runExecutionAction(executionId, action);
  if (!res.ok) return { error: res.error.message };
  refresh();
  return {};
}
