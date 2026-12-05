"use client";

import { useDashboardSocket } from "@/lib/realtime/use-dashboard-socket";

export function useMessageHints(conversationId: string, onHint: () => void) {
  useDashboardSocket({
    eventFilter: (type) => type === "message.created",
    onEvent: (e) => {
      if (e.data?.conversation_id === conversationId) onHint();
    },
    onReady: onHint,
  });
}
