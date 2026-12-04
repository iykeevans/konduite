import { Suspense } from "react";
import { ListSection, Row } from "@/components/project/list-section";
import { listTasks } from "@/lib/api/project-workspace";

export default function TasksPage({ params }: PageProps<"/workspaces/[workspaceId]/projects/[projectId]/tasks">) {
  return (
    <Suspense fallback={<p className="text-zinc-500">Loading tasks…</p>}>
      {params.then(({ projectId }) => (
        <Tasks projectId={projectId} />
      ))}
    </Suspense>
  );
}

async function Tasks({ projectId }: { projectId: string }) {
  const tasks = await listTasks(projectId);
  return (
    <ListSection title="Tasks" empty="No tasks in this project yet.">
      {tasks.map((t) => (
        <Row key={t.id} title={t.title} meta={t.status.replace("_", " ")} body={t.description || undefined} />
      ))}
    </ListSection>
  );
}
