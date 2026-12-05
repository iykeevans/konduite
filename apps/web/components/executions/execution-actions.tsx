"use client";

import { useState, useTransition } from "react";
import { executionAction } from "@/app/workspaces/[workspaceId]/executions/actions";
import { offeredActions, type ExecutionStatus } from "@/lib/api/execution-types";
import type { ExecutionAction } from "@/lib/api/executions";

const labels: Record<ExecutionAction, string> = { approve: "Approve", deny: "Deny", cancel: "Cancel run" };

export function ExecutionActions({ executionId, status }: { executionId: string; status: ExecutionStatus }) {
  const [error, setError] = useState<string>();
  const [pending, start] = useTransition();
  const actions = offeredActions(status);
  if (actions.length === 0) return null;

  const run = (action: ExecutionAction) =>
    start(async () => {
      const res = await executionAction(executionId, action);
      setError(res.error);
    });

  return (
    <div className="flex flex-col gap-1">
      <div className="flex gap-2">
        {actions.map((a) => (
          <button
            key={a}
            type="button"
            disabled={pending}
            onClick={() => run(a)}
            className="rounded border px-3 py-1 text-sm disabled:opacity-50"
          >
            {labels[a]}
          </button>
        ))}
      </div>
      {error ? (
        <p role="alert" className="text-sm text-red-700 dark:text-red-400">
          {error}
        </p>
      ) : null}
    </div>
  );
}
