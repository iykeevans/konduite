"use server";

import { issueWsTicket } from "@/lib/api/project-workspace";

// Trades the session for a single-use socket ticket. The JWT never reaches
// the browser; the ticket is the only credential the socket sees.
export async function getSocketTicket(): Promise<{ ticket: string; url: string } | null> {
  const res = await issueWsTicket();
  if (!res.ok) return null;
  const explicit = process.env.KONDUITE_WS_URL;
  const base = (explicit ?? process.env.KONDUITE_API_URL ?? "").replace(/\/$/, "").replace(/^http/, "ws");
  return { ticket: res.data.ticket, url: `${base}/api/v1/ws` };
}
