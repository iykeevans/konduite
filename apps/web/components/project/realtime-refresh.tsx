"use client";

import { useRouter } from "next/navigation";
import { useEffect, useRef } from "react";
import { useDashboardSocket } from "@/lib/realtime/use-dashboard-socket";

export function RealtimeRefresh({ projectId }: { projectId: string }) {
  const router = useRouter();
  const debounce = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => () => clearTimeout(debounce.current), []);

  const refresh = () => {
    clearTimeout(debounce.current);
    debounce.current = setTimeout(() => router.refresh(), 250);
  };

  useDashboardSocket({
    onEvent: (e) => {
      if (e.project_id === projectId) refresh();
    },
    onReconnect: refresh,
  });
  return null;
}
