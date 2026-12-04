"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  loadMessagesAction,
  promoteMessageAction,
  sendMessageAction,
  type PromoteKind,
} from "@/app/workspaces/[workspaceId]/conversations/actions";
import type { Message } from "@/lib/api/conversations";
import { renderWithMentions } from "./mentions";
import { useMessageHints } from "./use-realtime";

const buttonClass = "text-xs underline disabled:opacity-50";

function merge(current: Message[], incoming: Message[]): Message[] {
  const byId = new Map(current.map((m) => [m.id, m]));
  for (const m of incoming) byId.set(m.id, m);
  return [...byId.values()].sort((a, b) => a.sequence_number - b.sequence_number);
}

function who(m: Message, selfId: string) {
  if (m.sender.id === selfId) return "You";
  return `${m.sender.type} ${m.sender.id.slice(0, 8)}`;
}

export function ConversationView({
  conversationId,
  projectId,
  selfId,
  initial,
  initialCursor,
}: {
  conversationId: string;
  projectId: string | null;
  selfId: string;
  initial: Message[];
  initialCursor: string | null;
}) {
  const [messages, setMessages] = useState(initial);
  const [loadingMore, setLoadingMore] = useState(initialCursor !== null);
  const [error, setError] = useState<string | null>(null);
  const syncing = useRef(false);
  const lastSeq = useRef(initial.at(-1)?.sequence_number ?? 0);
  const cursorRef = useRef(initialCursor);

  const sync = useCallback(async () => {
    if (syncing.current) return;
    syncing.current = true;
    try {
      for (;;) {
        const res = await loadMessagesAction(
          conversationId,
          cursorRef.current ? { cursor: cursorRef.current } : { afterSeq: lastSeq.current },
        );
        if (!res.ok) {
          setError(res.error);
          return;
        }
        setError(null);
        cursorRef.current = res.nextCursor;
        if (res.items.length > 0) {
          lastSeq.current = Math.max(lastSeq.current, res.items[res.items.length - 1].sequence_number);
          setMessages((cur) => merge(cur, res.items));
        }
        if (!res.nextCursor) return;
      }
    } finally {
      syncing.current = false;
      setLoadingMore(false);
    }
  }, [conversationId]);

  useMessageHints(conversationId, () => void sync());

  useEffect(() => {
    if (initialCursor) void sync();
  }, [initialCursor, sync]);

  const [replyTo, setReplyTo] = useState<Message | null>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  // Kept until the send succeeds so a retry reuses it.
  const pendingKey = useRef<string | null>(null);

  async function send(e: React.FormEvent) {
    e.preventDefault();
    const content = text.trim();
    if (!content || sending) return;
    pendingKey.current ??= crypto.randomUUID();
    setSending(true);
    const res = await sendMessageAction(conversationId, pendingKey.current, content, replyTo?.id ?? null);
    setSending(false);
    if (!res.ok) {
      setError(res.error);
      return;
    }
    pendingKey.current = null;
    setError(null);
    setText("");
    setReplyTo(null);
    setMessages((cur) => merge(cur, [res.message]));
  }

  const roots = messages.filter((m) => !m.parent_id || !messages.some((p) => p.id === m.parent_id));
  const replies = (id: string) => messages.filter((m) => m.parent_id === id);

  const row = (m: Message, nested: boolean) => (
    <li key={m.id} className={nested ? "ml-6 border-l pl-3" : ""}>
      <MessageRow
        message={m}
        author={who(m, selfId)}
        conversationId={conversationId}
        projectId={projectId}
        onReply={nested ? undefined : () => setReplyTo(m)}
      />
      {!nested && replies(m.id).length > 0 && (
        <ul className="mt-2 flex flex-col gap-2">{replies(m.id).map((r) => row(r, true))}</ul>
      )}
    </li>
  );

  return (
    <div className="flex w-full flex-col gap-4">
      {roots.length === 0 ? (
        <p className="text-sm text-zinc-500">No messages yet.</p>
      ) : (
        <ul className="flex flex-col gap-4">{roots.map((m) => row(m, false))}</ul>
      )}
      {loadingMore && <p className="text-sm text-zinc-500">Loading more messages…</p>}
      {error && (
        <p role="alert" className="text-sm text-red-600">
          {error}
        </p>
      )}
      <form onSubmit={send} className="flex flex-col gap-2">
        {replyTo && (
          <p className="text-sm text-zinc-500">
            Replying to {who(replyTo, selfId)}{" "}
            <button type="button" className="underline" onClick={() => setReplyTo(null)}>
              Cancel
            </button>
          </p>
        )}
        <textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          rows={3}
          placeholder="Write a message. Use @name to mention someone."
          className="rounded border border-zinc-300 px-3 py-2 dark:border-zinc-700 dark:bg-zinc-900"
        />
        <button
          disabled={sending || !text.trim()}
          className="self-end rounded bg-zinc-900 px-4 py-2 text-white disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900"
        >
          Send
        </button>
      </form>
    </div>
  );
}

function MessageRow({
  message,
  author,
  conversationId,
  projectId,
  onReply,
}: {
  message: Message;
  author: string;
  conversationId: string;
  projectId: string | null;
  onReply?: () => void;
}) {
  const [note, setNote] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  async function promote(kind: PromoteKind) {
    if (!projectId) return;
    setBusy(true);
    const firstLine = message.content.split("\n")[0].trim().slice(0, 200) || kind;
    const res = await promoteMessageAction(kind, projectId, conversationId, firstLine, message.content);
    setBusy(false);
    setNote(res.ok ? `Created ${kind}.` : res.error);
  }

  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-baseline gap-2 text-xs text-zinc-500">
        <span className="font-medium">{author}</span>
        <time dateTime={message.created_at}>{new Date(message.created_at).toLocaleString()}</time>
        <span>#{message.sequence_number}</span>
      </div>
      <p className="whitespace-pre-wrap break-words">{renderWithMentions(message.content)}</p>
      <div className="flex gap-3">
        {onReply && (
          <button type="button" onClick={onReply} className={buttonClass}>
            Reply
          </button>
        )}
        {projectId &&
          (["task", "blocker", "decision"] as const).map((k) => (
            <button key={k} type="button" disabled={busy} onClick={() => promote(k)} className={buttonClass}>
              Create {k}
            </button>
          ))}
      </div>
      {note && <p className="text-xs text-zinc-500">{note}</p>}
    </div>
  );
}
