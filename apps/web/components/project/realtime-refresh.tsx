"use client";

import { useRouter } from "next/navigation";
import { useEffect } from "react";
import { getSocketTicket } from "./realtime-actions";

type Frame = { type: string; event?: { project_id?: string } };

// Holds the dashboard socket and refetches the page's server data when an
// event for this project arrives. The socket is a hint channel: events sent
// while it was down are not replayed, so every reconnect refetches too.
export function RealtimeRefresh({ projectId }: { projectId: string }) {
  const router = useRouter();

  useEffect(() => {
    let stopped = false;
    let socket: WebSocket | null = null;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let debounce: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;

    const refresh = () => {
      clearTimeout(debounce);
      debounce = setTimeout(() => router.refresh(), 250);
    };

    const schedule = () => {
      attempt += 1;
      retry = setTimeout(() => void connect(), Math.min(30_000, 1000 * 2 ** Math.min(attempt, 5)));
    };

    const connect = async () => {
      const t = await getSocketTicket().catch(() => null);
      if (stopped) return;
      if (!t) return schedule();
      const ws = new WebSocket(t.url);
      socket = ws;
      ws.onopen = () => ws.send(JSON.stringify({ type: "auth", ticket: t.ticket }));
      ws.onmessage = (m) => {
        let frame: Frame;
        try {
          frame = JSON.parse(String(m.data));
        } catch {
          return;
        }
        if (frame.type === "ready") {
          if (attempt > 0) refresh();
          attempt = 0;
        } else if (frame.type === "event" && frame.event?.project_id === projectId) {
          refresh();
        }
      };
      ws.onclose = () => {
        if (!stopped) schedule();
      };
    };

    void connect();
    return () => {
      stopped = true;
      clearTimeout(retry);
      clearTimeout(debounce);
      socket?.close();
    };
  }, [projectId, router]);

  return null;
}
