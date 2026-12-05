"use client";

import { useRouter } from "next/navigation";
import { useDashboardSocket } from "@/lib/realtime/use-dashboard-socket";

export function LiveRefresh({ workspaceId }: { workspaceId: string }) {
  const router = useRouter();
  useDashboardSocket({
    eventFilter: (type) => type.startsWith("runtime."),
    onEvent: (e) => {
      if (e.workspace_id === workspaceId) router.refresh();
    },
    onReady: () => router.refresh(),
  });
  return null;
}
