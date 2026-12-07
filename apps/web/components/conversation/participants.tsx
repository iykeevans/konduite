"use client";

import { useActionState } from "react";
import { addAgentAction, type AddAgentState } from "@/app/workspaces/[workspaceId]/conversations/actions";
import type { Agent } from "@/lib/api/agents";

export function Participants({
  conversationId,
  agents,
  joinedAgentIds,
  userCount,
}: {
  conversationId: string;
  agents: Agent[];
  joinedAgentIds: string[];
  userCount: number;
}) {
  const [state, action, pending] = useActionState<AddAgentState, FormData>(
    addAgentAction.bind(null, conversationId),
    {},
  );
  const joined = agents.filter((a) => joinedAgentIds.includes(a.id));
  const available = agents.filter((a) => !joinedAgentIds.includes(a.id));

  return (
    <section aria-label="Participants" className="flex flex-col gap-2 rounded border border-zinc-200 p-3 text-sm dark:border-zinc-800">
      <p className="text-zinc-600 dark:text-zinc-400">
        {userCount} {userCount === 1 ? "person" : "people"}
        {joined.length > 0 && (
          <>
            {" · agents: "}
            {joined.map((a) => a.display_name || `${a.provider}/${a.name}`).join(", ")}
          </>
        )}
      </p>
      {joined.length === 0 && (
        <p className="text-amber-700 dark:text-amber-400">
          No agent is in this conversation, so messages here reach nobody. Add one below.
        </p>
      )}
      {available.length > 0 ? (
        <form action={action} className="flex gap-2">
          <select name="agent_id" defaultValue="" aria-label="Agent to add" className="flex-1 rounded border border-zinc-300 bg-transparent p-1 dark:border-zinc-700">
            <option value="" disabled>
              Add an agent…
            </option>
            {available.map((a) => (
              <option key={a.id} value={a.id}>
                {a.display_name || `${a.provider}/${a.name}`} ({a.status})
              </option>
            ))}
          </select>
          <button disabled={pending} className="rounded bg-zinc-900 px-3 py-1 text-white disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900">
            {pending ? "Adding…" : "Add"}
          </button>
        </form>
      ) : (
        joined.length > 0 && <p className="text-zinc-500">Every agent in this workspace is already here.</p>
      )}
      {state.error && (
        <p role="alert" className="text-red-600">
          {state.error}
        </p>
      )}
    </section>
  );
}
