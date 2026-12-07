"use client";

import { useEffect, useState } from "react";
import { pushPublicKey, savePushSubscription } from "./actions";

function decodeKey(key: string) {
  const base64 = key.replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(base64 + "=".repeat((4 - (base64.length % 4)) % 4));
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

async function subscribe(publicKey: string) {
  const registration = await navigator.serviceWorker.ready;
  const sub =
    (await registration.pushManager.getSubscription()) ??
    (await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: decodeKey(publicKey) }));
  const json = sub.toJSON();
  return savePushSubscription({ endpoint: sub.endpoint, keys: { p256dh: json.keys!.p256dh, auth: json.keys!.auth } });
}

type State = "hidden" | "off" | "on" | "blocked" | "failed";

export function EnableNotifications() {
  const [state, setState] = useState<State>("hidden");
  const [publicKey, setPublicKey] = useState("");

  useEffect(() => {
    if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) return;
    (async () => {
      const key = await pushPublicKey();
      if (!key) return;
      setPublicKey(key);
      await navigator.serviceWorker.register("/sw.js", { scope: "/", updateViaCache: "none" });
      if (Notification.permission === "denied") return setState("blocked");
      if (Notification.permission !== "granted") return setState("off");
      const existing = await (await navigator.serviceWorker.ready).pushManager.getSubscription();
      // Saved again so the subscription follows whoever is signed in now.
      setState(existing && (await subscribe(key)) ? "on" : "off");
    })().catch(() => setState("failed"));
  }, []);

  async function enable() {
    try {
      if ((await Notification.requestPermission()) !== "granted") return setState("blocked");
      setState((await subscribe(publicKey)) ? "on" : "failed");
    } catch {
      setState("failed");
    }
  }

  if (state === "hidden") return null;
  if (state === "on") return <p className="text-sm text-zinc-500">Notifications are on for this browser.</p>;
  if (state === "blocked")
    return <p className="text-sm text-zinc-500">Notifications are blocked. Allow them in your browser settings.</p>;
  return (
    <p className="text-sm text-zinc-500">
      <button type="button" onClick={enable} className="underline">
        Enable notifications
      </button>
      {state === "failed" && " (that did not work, try again)"}
    </p>
  );
}
