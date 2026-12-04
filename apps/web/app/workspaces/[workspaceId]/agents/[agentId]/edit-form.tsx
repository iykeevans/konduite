"use client";

import { useActionState } from "react";
import type { Agent } from "@/lib/api/agents";
import { updateAgentAction, type FormState } from "../actions";

export function EditForm({ agent }: { agent: Agent }) {
  const [state, action, pending] = useActionState<FormState, FormData>(updateAgentAction.bind(null, agent.id), {});
  const input = "rounded border border-zinc-300 px-2 py-1 dark:border-zinc-700 dark:bg-zinc-900";
  return (
    <form action={action} className="flex flex-col gap-3">
      <label className="flex flex-col gap-1 text-sm">
        Display name
        <input name="display_name" defaultValue={agent.display_name ?? ""} maxLength={128} className={input} />
        {state.fields?.display_name && <span className="text-red-600">{state.fields.display_name}</span>}
      </label>
      <label className="flex flex-col gap-1 text-sm">
        Description
        <textarea name="description" defaultValue={agent.description ?? ""} maxLength={1000} rows={3} className={input} />
        {state.fields?.description && <span className="text-red-600">{state.fields.description}</span>}
      </label>
      <div className="flex items-center gap-3">
        <button
          disabled={pending}
          className="rounded bg-zinc-900 px-3 py-1 text-sm text-white disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900"
        >
          Save
        </button>
        {state.saved && <span className="text-sm text-green-700">Saved</span>}
      </div>
      {state.error && (
        <p role="alert" className="text-sm text-red-600">
          {state.error}
        </p>
      )}
    </form>
  );
}
