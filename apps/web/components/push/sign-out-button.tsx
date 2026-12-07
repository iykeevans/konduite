"use client";

import { signOut } from "@/app/login/actions";

// Unsubscribes first, so a shared browser stops showing this person's messages.
export function SignOutButton() {
  async function leave() {
    try {
      const registration = await navigator.serviceWorker?.getRegistration();
      await (await registration?.pushManager.getSubscription())?.unsubscribe();
    } finally {
      await signOut();
    }
  }
  return (
    <form action={leave}>
      <button className="rounded border border-zinc-300 px-4 py-2 dark:border-zinc-700">Sign out</button>
    </form>
  );
}
