import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { listConversations } from "@/lib/api/conversations";
import { CreateConversationForm } from "./create-conversation-form";

export default function ConversationsPage({ params }: PageProps<"/workspaces/[workspaceId]/conversations">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId }) => (
          <Conversations workspaceId={workspaceId} />
        ))}
      </Suspense>
    </main>
  );
}

async function Conversations({ workspaceId }: { workspaceId: string }) {
  const conversations = await listConversations(workspaceId);
  if (!conversations) notFound();

  return (
    <div className="flex w-full max-w-2xl flex-col gap-6">
      <Link href={`/workspaces/${workspaceId}`} className="text-sm underline">
        Back to workspace
      </Link>
      <h1 className="text-2xl font-semibold">Conversations</h1>
      <CreateConversationForm workspaceId={workspaceId} />
      {conversations.length === 0 ? (
        <p className="text-sm text-zinc-500">No conversations yet.</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {conversations.map((c) => (
            <li key={c.id}>
              <Link href={`/workspaces/${workspaceId}/conversations/${c.id}`} className="underline">
                {c.title || "Untitled conversation"}
              </Link>
              <span className="ml-2 text-xs text-zinc-500">{c.last_seq} messages</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
