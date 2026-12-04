"use client";

import { useActionState } from "react";
import { deleteAgentAction, type FormState } from "../actions";

export function RemoveButton({ workspaceId, agentId }: { workspaceId: string; agentId: string }) {
  const [state, action, pending] = useActionState<FormState>(deleteAgentAction.bind(null, workspaceId, agentId), {});
  return (
    <form action={action} className="flex flex-col gap-2">
      <button
        disabled={pending}
        onClick={(e) => {
          if (!confirm("Remove this agent and revoke its access to every project?")) e.preventDefault();
        }}
        className="self-start text-sm text-red-600 disabled:opacity-50"
      >
        Remove agent and revoke access
      </button>
      {state.error && (
        <p role="alert" className="text-sm text-red-600">
          {state.error}
        </p>
      )}
    </form>
  );
}
