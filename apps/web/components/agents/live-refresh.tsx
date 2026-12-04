"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { wsTicketAction } from "./actions";

// The socket is a hint channel (docs/protocols/dashboard-websocket.md): any
// runtime event, or a reconnect, refetches the server-rendered page. The
// browser never filters; the API scopes events per connection.
export function LiveRefresh({ workspaceId }: { workspaceId: string }) {
  const router = useRouter();

  useEffect(() => {
    const configured = process.env.NEXT_PUBLIC_KONDUITE_WS_URL;
    if (!configured) return;
    const base = configured.replace(/\/$/, "");
    let socket: WebSocket | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;
    let stopped = false;

    function retry() {
      timer = setTimeout(connect, Math.min(30_000, 1000 * 2 ** attempt++));
    }

    async function connect() {
      const ticket = await wsTicketAction();
      if (stopped) return;
      if (!ticket) return retry();
      const ws = new WebSocket(`${base}/api/v1/ws`);
      socket = ws;
      ws.onopen = () => ws.send(JSON.stringify({ type: "auth", ticket }));
      ws.onmessage = (e) => {
        if (typeof e.data !== "string") return;
        let frame: { type?: string; event?: { type?: string; workspace_id?: string } };
        try {
          frame = JSON.parse(e.data);
        } catch {
          return;
        }
        if (frame.type === "ready") {
          attempt = 0;
          router.refresh();
        } else if (
          frame.type === "event" &&
          frame.event?.workspace_id === workspaceId &&
          frame.event.type?.startsWith("runtime.")
        ) {
          router.refresh();
        }
      };
      ws.onclose = () => {
        if (!stopped) retry();
      };
    }

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      socket?.close();
    };
  }, [workspaceId, router]);

  return null;
}
