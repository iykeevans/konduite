"use client";

import { useEffect, useRef } from "react";
import { wsTicketAction } from "@/app/workspaces/[workspaceId]/conversations/actions";

// The socket is a hint channel: it says "something changed", and the caller
// refetches. Events missed while disconnected are not replayed, so onHint also
// fires after every (re)connect.
export function useMessageHints(conversationId: string, onHint: () => void) {
  const cb = useRef(onHint);
  useEffect(() => {
    cb.current = onHint;
  });

  useEffect(() => {
    const base = process.env.NEXT_PUBLIC_KONDUITE_WS_URL;
    if (!base) return;
    const url = `${base.replace(/\/$/, "")}/api/v1/ws`;
    let stopped = false;
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;

    const reconnect = () => {
      if (stopped) return;
      attempt += 1;
      timer = setTimeout(() => void connect(), Math.min(30_000, 1000 * 2 ** attempt));
    };

    async function connect() {
      const t = await wsTicketAction().catch(() => ({ ok: false as const }));
      if (stopped) return;
      if (!t.ok) return reconnect();
      const ws = new WebSocket(url);
      socket = ws;
      ws.onopen = () => ws.send(JSON.stringify({ type: "auth", ticket: t.ticket }));
      ws.onmessage = (e) => {
        let frame: { type?: string; event?: { type?: string; data?: { conversation_id?: string } } };
        try {
          frame = JSON.parse(String(e.data));
        } catch {
          return;
        }
        if (frame.type === "ready") {
          attempt = 0;
          cb.current();
        } else if (
          frame.type === "event" &&
          frame.event?.type === "message.created" &&
          frame.event.data?.conversation_id === conversationId
        ) {
          cb.current();
        }
      };
      ws.onclose = reconnect;
    }

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      if (socket) {
        socket.onclose = null;
        socket.close();
      }
    };
  }, [conversationId]);
}
