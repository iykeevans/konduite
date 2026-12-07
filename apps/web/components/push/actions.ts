"use server";

import { api } from "@/lib/api/client";

// null means the server has web push switched off.
export async function pushPublicKey(): Promise<string | null> {
  const res = await api<{ public_key: string }>("/push/vapid-key");
  return res.ok ? res.data.public_key : null;
}

export async function savePushSubscription(sub: { endpoint: string; keys: { p256dh: string; auth: string } }) {
  const res = await api<{ id: string }>("/push/subscriptions", { method: "POST", body: sub });
  return res.ok;
}
