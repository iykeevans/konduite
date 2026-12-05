"use client";

import { useEffect, useRef } from "react";
import { useRouter } from "next/navigation";
import { useDashboardSocket } from "@/lib/realtime/use-dashboard-socket";

const REFRESH_TYPES = new Set([
  "message.created",
  "runtime.connected",
  "runtime.disconnected",
  "task.created",
  "task.updated",
  "task.assigned",
  "blocker.created",
  "blocker.resolved",
  "decision.created",
  "decision.resolved",
  "agent_session.created",
  "agent_session.updated",
]);

export function LiveRefresh({ workspaceId }: { workspaceId: string }) {
  const router = useRouter();
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(timer.current), []);

  const refresh = () => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => router.refresh(), 300);
  };

  useDashboardSocket({
    eventFilter: (type) => REFRESH_TYPES.has(type),
    onEvent: (e) => {
      if (e.workspace_id === workspaceId) refresh();
    },
    onReconnect: refresh,
  });
  return null;
}
