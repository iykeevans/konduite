"use client";

import { useEffect, useRef } from "react";
import { useRouter } from "next/navigation";

type Props = {
  workspaceId: string;
  getTicket: () => Promise<{ ticket: string; url: string } | null>;
};

const REFRESH_TYPES = new Set(["message.created", "runtime.connected", "runtime.disconnected"]);
const MAX_BACKOFF_MS = 30_000;

// Events are only hints: the page re-renders on the server and the API decides
// what the user sees. Nothing in a frame is displayed or filtered here.
export function LiveRefresh({ workspaceId, getTicket }: Props) {
  const router = useRouter();
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => {
    let closed = false;
    let socket: WebSocket | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;

    const refresh = () => {
      clearTimeout(timer.current);
      timer.current = setTimeout(() => router.refresh(), 300);
    };

    const reconnect = () => {
      attempt += 1;
      retry = setTimeout(connect, Math.min(MAX_BACKOFF_MS, 1000 * 2 ** attempt));
    };

    const connect = async () => {
      const t = await getTicket().catch(() => null);
      if (closed) return;
      if (!t) return reconnect();
      const s = new WebSocket(t.url);
      socket = s;
      s.onopen = () => s.send(JSON.stringify({ type: "auth", ticket: t.ticket }));
      s.onmessage = (e) => {
        let f: { type?: string; event?: { type?: string; workspace_id?: string } };
        try {
          f = JSON.parse(String(e.data));
        } catch {
          return;
        }
        if (f.type === "ready") {
          // Events sent while disconnected are not replayed.
          if (attempt > 0) refresh();
          attempt = 0;
        } else if (f.type === "event" && f.event?.workspace_id === workspaceId && REFRESH_TYPES.has(f.event.type ?? "")) {
          refresh();
        }
      };
      s.onclose = () => {
        if (!closed) reconnect();
      };
    };

    connect();
    return () => {
      closed = true;
      clearTimeout(retry);
      clearTimeout(timer.current);
      socket?.close();
    };
  }, [workspaceId, getTicket, router]);

  return null;
}
