import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listBlockers } from "@/lib/api/project-workspace";

export default function BlockersPage({ params }: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/blockers">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading blockers…</p>}>
      {params.then(({ projectId }) => (
        <Blockers projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Blockers({ projectId }: { projectId: string }) {
  const blockers = await listBlockers(projectId);
  return (
    <ListSection title="Blockers" empty="No blockers raised.">
      {blockers.map((b) => (
        <Row
          key={b.id}
          title={b.title}
          meta={b.status}
          body={b.status === "resolved" && b.resolution ? `Resolved: ${b.resolution}` : b.description || undefined}
        />
      ))}
    </ListSection>
  );
}
