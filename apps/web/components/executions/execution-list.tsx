"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useCallback, useRef } from "react";
import type { Execution } from "@/lib/api/execution-types";
import { requestSocketTicket } from "@/app/workspaces/[workspaceId]/executions/actions";
import { StatusBadge } from "./status-badge";
import { useDashboardEvents } from "./use-dashboard-events";

// The socket only says "something changed"; the list is refetched from the
// API (server component refresh) so filters and authorization stay server-side.
export function ExecutionList({
  workspaceId,
  executions,
  agentLabels,
}: {
  workspaceId: string;
  executions: Execution[];
  agentLabels: Record<string, string>;
}) {
  const router = useRouter();
  const last = useRef(0);
  const refresh = useCallback(() => {
    const now = Date.now();
    if (now - last.current < 1000) return;
    last.current = now;
    router.refresh();
  }, [router]);

  const conn = useDashboardEvents({
    getTicket: requestSocketTicket,
    onEvent: (e) => {
      if (e.workspace_id === workspaceId && e.type.startsWith("execution.")) refresh();
    },
    onReconnect: refresh,
  });

  return (
    <div className="flex flex-col gap-2">
      <p className="text-xs text-zinc-500">
        {conn === "live"
          ? "Live"
          : conn === "unconfigured"
            ? "Live updates are off (NEXT_PUBLIC_KONDUITE_WS_URL not set)"
            : "Connecting…"}
      </p>
      {executions.length === 0 ? (
        <p className="text-sm text-zinc-500">No executions match.</p>
      ) : (
        <ul className="flex flex-col divide-y divide-zinc-200 dark:divide-zinc-800">
          {executions.map((x) => (
            <li key={x.id} className="flex items-center justify-between gap-3 py-2">
              <Link href={`/workspaces/${workspaceId}/executions/${x.id}`} className="underline">
                {agentLabels[x.agent_id] ?? x.agent_id}
              </Link>
              <span className="flex items-center gap-3">
                <time className="text-xs text-zinc-500" dateTime={x.created_at}>
                  {new Date(x.created_at).toLocaleString()}
                </time>
                <StatusBadge status={x.status} />
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
