"use client";

import { useActionState } from "react";
import { createConversationAction, type CreateConversationState } from "./actions";

export function CreateConversationForm({ workspaceId }: { workspaceId: string }) {
  const [state, action, pending] = useActionState<CreateConversationState, FormData>(
    createConversationAction.bind(null, workspaceId),
    {},
  );
  return (
    <form action={action} className="flex flex-col gap-2">
      <div className="flex gap-2">
        <input
          name="title"
          maxLength={200}
          placeholder="Title (optional)"
          className="flex-1 rounded border border-zinc-300 px-3 py-2 dark:border-zinc-700 dark:bg-zinc-900"
        />
        <button disabled={pending} className="rounded bg-zinc-900 px-4 py-2 text-white disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900">
          Start
        </button>
      </div>
      {state.error && (
        <p role="alert" className="text-sm text-red-600">
          {state.fields?.title ?? state.error}
        </p>
      )}
    </form>
  );
}
