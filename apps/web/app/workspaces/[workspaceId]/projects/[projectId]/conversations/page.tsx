import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listConversations } from "@/lib/api/project-workspace";

export default function ConversationsPage({
  params,
}: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/conversations">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading conversations…</p>}>
      {params.then(({ workspaceId, projectId }) => (
        <Conversations workspaceId={workspaceId} projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Conversations({ workspaceId, projectId }: { workspaceId: string; projectId: string }) {
  const conversations = await listConversations(workspaceId, projectId);
  return (
    <ListSection title="Conversations" empty="No conversations in this project yet.">
      {conversations.map((c) => (
        <Row
          key={c.id}
          title={c.title || "Untitled conversation"}
          meta={`${c.last_seq} messages · updated ${new Date(c.updated_at).toLocaleString("en-US")}`}
        />
      ))}
    </ListSection>
  );
}
