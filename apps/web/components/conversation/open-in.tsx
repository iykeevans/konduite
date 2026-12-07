import Link from "next/link";

// Only the id and a trimmed title go into the prompt: the title is a teammate's
// text, and message content must never reach another app's prompt through a URL.
function handoffPrompt(id: string, title: string) {
  const safeTitle = title.replace(/[\p{Cc}\p{Cf}"]/gu, " ").slice(0, 60).trim();
  return `Use the konduite tools to read conversation ${id}${safeTitle ? ` (titled "${safeTitle}")` : ""} and help me reply. Only send a reply with send_message once I approve it.`;
}

export function OpenIn({ conversationId, title }: { conversationId: string; title: string }) {
  const q = encodeURIComponent(handoffPrompt(conversationId, title));
  const targets = [
    { label: "Claude Code", href: `claude-cli://open?q=${q}` },
    { label: "Claude Desktop", href: `claude://claude.ai/new?q=${q}` },
    { label: "Codex", href: `codex://new?prompt=${q}` },
  ];
  return (
    <p className="flex flex-wrap items-center gap-3 text-sm text-zinc-500">
      Open in
      {targets.map((t) => (
        <a key={t.label} href={t.href} className="underline">
          {t.label}
        </a>
      ))}
      <Link href="/setup/chat" className="underline">
        Set up
      </Link>
    </p>
  );
}
