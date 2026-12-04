import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listDecisions } from "@/lib/api/project-workspace";

export default function DecisionsPage({
  params,
}: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/decisions">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading decisions…</p>}>
      {params.then(({ projectId }) => (
        <Decisions projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Decisions({ projectId }: { projectId: string }) {
  const decisions = await listDecisions(projectId);
  return (
    <ListSection title="Decisions" empty="No decisions recorded.">
      {decisions.map((d) => (
        <Row key={d.id} title={d.title} meta={d.status} body={d.outcome || d.description || undefined} />
      ))}
    </ListSection>
  );
}
