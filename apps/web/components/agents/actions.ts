"use server";

import { createWsTicket } from "@/lib/api/agents";

export async function wsTicketAction(): Promise<string | null> {
  const res = await createWsTicket();
  return res.ok ? res.data.ticket : null;
}
