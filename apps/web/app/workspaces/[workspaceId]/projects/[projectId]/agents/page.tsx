import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listAgents } from "@/lib/api/project-workspace";

export default function AgentsPage({ params }: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/agents">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading agents…</p>}>
      {params.then(({ workspaceId, projectId }) => (
        <Agents workspaceId={workspaceId} projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Agents({ workspaceId, projectId }: { workspaceId: string; projectId: string }) {
  const agents = await listAgents(workspaceId, projectId);
  return (
    <ListSection title="Agents" empty="No agents have access to this project yet.">
      {agents.map((a) => (
        <Row key={a.id} title={a.display_name ?? a.name} meta={`${a.provider} · ${a.status}`} body={a.description ?? undefined} />
      ))}
    </ListSection>
  );
}
