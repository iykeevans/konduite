import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listActivity } from "@/lib/api/project-workspace";

export default function ActivityPage({ params }: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/activity">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading activity…</p>}>
      {params.then(({ projectId }) => (
        <Activity projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Activity({ projectId }: { projectId: string }) {
  const items = await listActivity(projectId);
  return (
    <ListSection title="Activity" empty="Nothing has happened in this project yet.">
      {items.map((i) => (
        <Row key={i.id} title={i.kind} meta={new Date(i.occurred_at).toLocaleString("en-US")} body={`by ${i.actor.type} ${i.actor.id}`} />
      ))}
    </ListSection>
  );
}
