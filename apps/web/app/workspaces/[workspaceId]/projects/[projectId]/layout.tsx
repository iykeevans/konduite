import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { getProject } from "@/lib/api/projects";
import { ProjectTabs } from "@/components/project/project-tabs";
import { RealtimeRefresh } from "@/components/project/realtime-refresh";

export default function ProjectLayout({
  children,
  params,
}: LayoutProps<"/workspaces/[workspaceId]/projects/[projectId]">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId, projectId }) => (
          <Frame workspaceId={workspaceId} projectId={projectId}>
            {children}
          </Frame>
        ))}
      </Suspense>
    </main>
  );
}

async function Frame({
  workspaceId,
  projectId,
  children,
}: {
  workspaceId: string;
  projectId: string;
  children: React.ReactNode;
}) {
  const project = await getProject(projectId);
  if (!project || project.workspace_id !== workspaceId) notFound();

  return (
    <div className="flex w-full max-w-2xl flex-col gap-6">
      <RealtimeRefresh projectId={projectId} />
      <header className="flex flex-col items-center gap-2 text-center">
        <Link href={`/workspaces/${workspaceId}`} className="text-sm underline">
          Back to workspace
        </Link>
        <h1 className="text-2xl font-semibold">{project.name}</h1>
      </header>
      <ProjectTabs basePath={`/workspaces/${workspaceId}/projects/${projectId}`} />
      {children}
    </div>
  );
}
