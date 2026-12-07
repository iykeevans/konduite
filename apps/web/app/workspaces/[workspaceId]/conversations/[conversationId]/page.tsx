import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ConversationView } from "@/components/conversation/conversation-view";
import { OpenIn } from "@/components/conversation/open-in";
import { EnableNotifications } from "@/components/push/enable-notifications";
import { Participants } from "@/components/conversation/participants";
import { listAgents } from "@/lib/api/agents";
import { getConversation, listMessages } from "@/lib/api/conversations";
import { createClient } from "@/lib/supabase/server";

export default function ConversationPage({
  params,
}: PageProps<"/workspaces/[workspaceId]/conversations/[conversationId]">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId, conversationId }) => (
          <Conversation workspaceId={workspaceId} id={conversationId} />
        ))}
      </Suspense>
    </main>
  );
}

async function Conversation({ workspaceId, id }: { workspaceId: string; id: string }) {
  const conversation = await getConversation(id);
  if (!conversation || conversation.workspace_id !== workspaceId) notFound();
  const [page, claims, agents] = await Promise.all([
    listMessages(id, {}),
    createClient().then((s) => s.auth.getClaims()),
    listAgents(workspaceId),
  ]);
  const participants = conversation.participants ?? [];

  return (
    <div className="flex w-full max-w-2xl flex-col gap-6">
      <Link href={`/workspaces/${workspaceId}/conversations`} className="text-sm underline">
        All conversations
      </Link>
      <h1 className="text-2xl font-semibold">{conversation.title || "Untitled conversation"}</h1>
      <OpenIn conversationId={id} title={conversation.title} />
      <EnableNotifications />
      <Participants
        conversationId={id}
        agents={agents}
        joinedAgentIds={participants.filter((p) => p.type === "agent").map((p) => p.id)}
        userCount={participants.filter((p) => p.type === "user").length}
      />
      <ConversationView
        conversationId={id}
        projectId={conversation.project_id}
        selfId={claims.data?.claims.sub ?? ""}
        initial={page.items}
        initialCursor={page.nextCursor}
      />
    </div>
  );
}
