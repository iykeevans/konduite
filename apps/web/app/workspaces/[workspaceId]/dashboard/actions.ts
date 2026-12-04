"use server";

import { issueWsTicket } from "@/lib/api/dashboard";

// The browser has no API credential, so the server issues a single-use ticket
// and the socket URL.
export async function wsTicketAction(): Promise<{ ticket: string; url: string } | null> {
  const t = await issueWsTicket();
  const base = process.env.KONDUITE_API_URL;
  if (!t || !base) return null;
  return { ticket: t.ticket, url: `${base.replace(/\/$/, "").replace(/^http/, "ws")}/api/v1/ws` };
}
