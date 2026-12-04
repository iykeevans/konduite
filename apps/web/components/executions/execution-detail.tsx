"use client";

import { useCallback, useState } from "react";
import { isTerminal, type Execution, type ExecutionEvent } from "@/lib/api/execution-types";
import { requestSocketTicket } from "@/app/workspaces/[workspaceId]/executions/actions";
import { StatusBadge } from "./status-badge";
import { useDashboardEvents } from "./use-dashboard-events";

// Expected socket events (not on the server's allow-list yet, see the PR).
// Both carry ids only, so the page refetches instead of trusting a payload:
//   execution.updated  data: { execution_id }
//   execution.event    data: { execution_id, seq }
export function ExecutionDetail({
  workspaceId,
  initial,
  initialEvents,
}: {
  workspaceId: string;
  initial: Execution;
  initialEvents: ExecutionEvent[];
}) {
  const [execution, setExecution] = useState(initial);
  const [events, setEvents] = useState(initialEvents);

  const refetch = useCallback(async () => {
    const res = await fetch(`/workspaces/${workspaceId}/executions/${initial.id}/state`, { cache: "no-store" });
    if (!res.ok) return;
    const body: { execution: Execution; events: ExecutionEvent[] } = await res.json();
    setExecution(body.execution);
    setEvents(body.events);
  }, [workspaceId, initial.id]);

  const conn = useDashboardEvents({
    getTicket: requestSocketTicket,
    onEvent: (e) => {
      if (e.workspace_id === workspaceId && e.data?.execution_id === initial.id && e.type.startsWith("execution.")) {
        void refetch();
      }
    },
    onReconnect: () => void refetch(),
  });

  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-2">
        <div className="flex items-center gap-3">
          <StatusBadge status={execution.status} />
          <span className="text-xs text-zinc-500">
            {isTerminal(execution.status)
              ? "Finished"
              : conn === "live"
                ? "Live"
                : conn === "unconfigured"
                  ? "Live updates are off (NEXT_PUBLIC_KONDUITE_WS_URL not set)"
                  : "Connecting…"}
          </span>
        </div>
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 text-sm">
          <dt className="text-zinc-500">Started</dt>
          <dd>{execution.started_at ? new Date(execution.started_at).toLocaleString() : "Not started"}</dd>
          <dt className="text-zinc-500">Finished</dt>
          <dd>{execution.finished_at ? new Date(execution.finished_at).toLocaleString() : "Not finished"}</dd>
        </dl>
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Events</h2>
        {events.length === 0 ? (
          <p className="text-sm text-zinc-500">No events yet.</p>
        ) : (
          <ol className="flex flex-col gap-1 font-mono text-xs">
            {events.map((ev) => (
              <li key={ev.id} className="flex gap-3">
                <span className="text-zinc-500">{ev.seq}</span>
                <span className="font-semibold">{ev.kind}</span>
                <span className="break-all text-zinc-600 dark:text-zinc-400">{JSON.stringify(ev.data)}</span>
              </li>
            ))}
          </ol>
        )}
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Result</h2>
        {!isTerminal(execution.status) ? (
          <p className="text-sm text-zinc-500">The result appears when the execution finishes.</p>
        ) : execution.result?.error ? (
          <p className="text-sm text-red-700 dark:text-red-400">{execution.result.error}</p>
        ) : execution.result?.summary ? (
          <p className="text-sm whitespace-pre-wrap">{execution.result.summary}</p>
        ) : (
          <p className="text-sm text-zinc-500">No result was recorded.</p>
        )}
      </section>
    </div>
  );
}
