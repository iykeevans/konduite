"use client";

import { useEffect, useRef, useState } from "react";
import { requestWsTicket } from "./ticket";
import { backoffDelay, dashboardSocketUrl, type DashboardEvent } from "./socket";

export type { DashboardEvent };
export type SocketState = "unconfigured" | "connecting" | "open" | "reconnecting";

type Options = {
  onEvent?: (event: DashboardEvent) => void;
  eventFilter?: (type: string) => boolean;
  onReady?: () => void;
  onReconnect?: () => void;
};

// The socket is a hint channel (docs/protocols/dashboard-websocket.md): events
// missed while disconnected are not replayed, so callers refetch in onReconnect.
// The API scopes events per connection; nothing here filters for authorization.
export function useDashboardSocket(opts: Options): SocketState {
  const url = dashboardSocketUrl(process.env.NEXT_PUBLIC_KONDUITE_WS_URL);
  const [state, setState] = useState<SocketState>(url ? "connecting" : "unconfigured");
  const handlers = useRef(opts);
  useEffect(() => {
    handlers.current = opts;
  });

  useEffect(() => {
    if (!url) return;
    let stopped = false;
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;
    let opened = false;

    const schedule = () => {
      if (stopped) return;
      setState("reconnecting");
      timer = setTimeout(() => void connect(), backoffDelay(attempt++));
    };

    const connect = async () => {
      const ticket = await requestWsTicket().catch(() => null);
      if (stopped) return;
      if (!ticket) return schedule();
      const ws = new WebSocket(url);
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
        const h = handlers.current;
        if (frame.type === "ready") {
          attempt = 0;
          setState("open");
          h.onReady?.();
          if (opened) h.onReconnect?.();
          opened = true;
        } else if (frame.type === "event" && frame.event) {
          if (!h.eventFilter || h.eventFilter(frame.event.type)) h.onEvent?.(frame.event);
        }
      };
      ws.onclose = schedule;
    };

    void connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      if (socket) {
        socket.onclose = null;
        socket.close();
      }
    };
  }, [url]);

  return state;
}
