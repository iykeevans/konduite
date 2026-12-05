"use server";

import { api } from "@/lib/api/client";

export async function requestWsTicket(): Promise<string | null> {
  const res = await api<{ ticket: string; expires_in: number }>("/ws/tickets", { method: "POST" });
  return res.ok ? res.data.ticket : null;
}
