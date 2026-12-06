"use client";

import { useRouter } from "next/navigation";
import { useCallback, useRef } from "react";
import {
  failureLabel,
  isExecutionEvent,
  isMessageEvent,
  isTerminal,
  statusLabel,
  type Execution,
  type ExecutionEvent,
} from "@/lib/api/execution-types";
import { ExecutionActions } from "./execution-actions";
import { StatusBadge } from "./status-badge";
import { useDashboardSocket } from "@/lib/realtime/use-dashboard-socket";

// Both realtime events carry ids only, so a hint re-renders the server
// component, which reads the execution and its events from the API again.
export function ExecutionDetail({
  workspaceId,
  execution,
  events,
  truncated,
  output,
}: {
  workspaceId: string;
  execution: Execution;
  events: ExecutionEvent[];
  truncated: boolean;
  output: string | null;
}) {
  const router = useRouter();
  const last = useRef(0);
  const refresh = useCallback(() => {
    const now = Date.now();
    if (now - last.current < 1000) return;
    last.current = now;
    router.refresh();
  }, [router]);

  const conn = useDashboardSocket({
    eventFilter: (type) => isExecutionEvent(type) || isMessageEvent(type),
    onEvent: (e) => {
      if (e.workspace_id !== workspaceId) return;
      if (isMessageEvent(e.type)) {
        if (execution.status === "succeeded" && !output && e.data?.conversation_id === execution.conversation_id) refresh();
      } else if (e.data?.execution_id === execution.id) refresh();
    },
    onReconnect: refresh,
  });

  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-3">
        <div className="flex items-center gap-3">
          <StatusBadge status={execution.status} reason={execution.failure_reason} />
          <span className="text-xs text-zinc-500">
            {isTerminal(execution.status)
              ? "Finished"
              : conn === "open"
                ? "Live"
                : conn === "unconfigured"
                  ? "Live updates are off (NEXT_PUBLIC_KONDUITE_WS_URL not set)"
                  : "Connecting…"}
          </span>
        </div>
        <ExecutionActions executionId={execution.id} status={execution.status} />
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 text-sm">
          <dt className="text-zinc-500">Created</dt>
          <dd>{new Date(execution.created_at).toLocaleString()}</dd>
          <dt className="text-zinc-500">Started</dt>
          <dd>{execution.started_at ? new Date(execution.started_at).toLocaleString() : "Not started"}</dd>
          <dt className="text-zinc-500">Finished</dt>
          <dd>{execution.finished_at ? new Date(execution.finished_at).toLocaleString() : "Not finished"}</dd>
          <dt className="text-zinc-500">Message delivery</dt>
          <dd>{execution.receipt ? execution.receipt.status : "Not delivered to the agent"}</dd>
          {execution.status === "failed" && failureLabel(execution.failure_reason) ? (
            <>
              <dt className="text-zinc-500">Failure</dt>
              <dd className="text-red-700 dark:text-red-400">{failureLabel(execution.failure_reason)}</dd>
            </>
          ) : null}
        </dl>
      </section>

      {output ? (
        <section className="flex flex-col gap-2">
          <h2 className="text-lg font-medium">Output</h2>
          <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded border border-zinc-200 p-3 text-xs dark:border-zinc-800">
            {output}
          </pre>
        </section>
      ) : null}

      <section className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">History</h2>
        {events.length === 0 ? (
          <p className="text-sm text-zinc-500">No events yet.</p>
        ) : (
          <ol className="flex flex-col gap-1 text-xs">
            {events.map((ev) => (
              <li key={ev.seq} className="flex flex-wrap gap-3">
                <span className="font-mono text-zinc-500">{ev.seq}</span>
                <span className="font-semibold">
                  {ev.from_status ? `${statusLabel(ev.from_status)} → ` : ""}
                  {statusLabel(ev.to_status, ev.reason)}
                </span>
                <time className="text-zinc-500" dateTime={ev.occurred_at}>
                  {new Date(ev.occurred_at).toLocaleString()}
                </time>
              </li>
            ))}
          </ol>
        )}
        {truncated ? <p className="text-xs text-zinc-500">Older history is cut off; only the first rows are shown.</p> : null}
      </section>
    </div>
  );
}
