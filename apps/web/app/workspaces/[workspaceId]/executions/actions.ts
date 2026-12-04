"use server";

import { api } from "@/lib/api/client";

// Browsers cannot send an Authorization header on a WebSocket, so the signed-in
// user's ticket is fetched here, on the server, and handed to the client once.
export async function requestSocketTicket(): Promise<string | null> {
  const res = await api<{ ticket: string; expires_in: number }>("/ws/tickets", { method: "POST" });
  return res.ok ? res.data.ticket : null;
}
