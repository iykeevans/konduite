"use client";

import { useEffect, useRef, useState } from "react";

export type DashboardEvent = {
  id: string;
  type: string;
  version: number;
  occurred_at: string;
  workspace_id: string;
  project_id?: string;
  correlation_id: string;
  data: Record<string, unknown>;
};

export type ConnectionState = "connecting" | "live" | "reconnecting" | "unconfigured";

// Client for the dashboard socket (docs/protocols/dashboard-websocket.md):
// ticket from a server action, ticket in the first frame, events as hints.
// Events missed while disconnected are not replayed, so onReconnect lets the
// caller refetch. The server decides what this user may see; nothing is
// filtered here beyond picking the event types a page cares about.
export function useDashboardEvents(opts: {
  getTicket: () => Promise<string | null>;
  onEvent: (e: DashboardEvent) => void;
  onReconnect?: () => void;
}): ConnectionState {
  const wsBase = process.env.NEXT_PUBLIC_KONDUITE_WS_URL;
  const wsUrl = wsBase ? `${wsBase.replace(/\/$/, "")}/api/v1/ws` : undefined;
  const [state, setState] = useState<ConnectionState>(wsUrl ? "connecting" : "unconfigured");
  const handlers = useRef(opts);
  useEffect(() => {
    handlers.current = opts;
  });

  useEffect(() => {
    if (!wsUrl) return;
    let stopped = false;
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;
    let opened = false;

    const schedule = () => {
      if (stopped) return;
      setState("reconnecting");
      const delay = Math.min(30_000, 1000 * 2 ** attempt++);
      timer = setTimeout(connect, delay);
    };

    const connect = async () => {
      const ticket = await handlers.current.getTicket().catch(() => null);
      if (stopped) return;
      if (!ticket) return schedule();
      const ws = new WebSocket(wsUrl);
      socket = ws;
      ws.onopen = () => ws.send(JSON.stringify({ type: "auth", ticket }));
      ws.onmessage = (m) => {
        if (typeof m.data !== "string") return;
        let frame: { type?: string; event?: DashboardEvent };
        try {
          frame = JSON.parse(m.data);
        } catch {
          return;
        }
        if (frame.type === "ready") {
          attempt = 0;
          setState("live");
          if (opened) handlers.current.onReconnect?.();
          opened = true;
        } else if (frame.type === "event" && frame.event) {
          handlers.current.onEvent(frame.event);
        }
      };
      ws.onclose = () => schedule();
    };

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      socket?.close();
    };
  }, [wsUrl]);

  return state;
}
