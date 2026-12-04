import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { getAgent, getRuntime, listAgents } from "@/lib/api/agents";
import { listProjects } from "@/lib/api/projects";
import { LiveRefresh } from "@/components/agents/live-refresh";
import { StatusBadge } from "@/components/agents/status-badge";
import { EditForm } from "./edit-form";
import { RemoveButton } from "./remove-button";

export default function AgentPage({ params }: PageProps<"/workspaces/[workspaceId]/agents/[agentId]">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-8 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId, agentId }) => (
          <AgentDetails workspaceId={workspaceId} id={agentId} />
        ))}
      </Suspense>
    </main>
  );
}

function when(iso: string | null) {
  return iso ? new Date(iso).toISOString().replace("T", " ").slice(0, 16) + " UTC" : "never";
}

async function AgentDetails({ workspaceId, id }: { workspaceId: string; id: string }) {
  const agent = await getAgent(id);
  if (!agent || agent.workspace_id !== workspaceId) notFound();
  const runtime = await getRuntime(agent.runtime_id);
  const caps = Object.entries(agent.capabilities).filter(([, v]) => v);

  return (
    <div className="flex w-full max-w-2xl flex-col gap-8">
      <LiveRefresh workspaceId={workspaceId} />
      <header className="flex flex-col gap-2">
        <Link href={`/workspaces/${workspaceId}/agents`} className="text-sm underline">
          Back to agents
        </Link>
        <div className="flex items-center gap-3">
          <h1 className="text-2xl font-semibold">{agent.display_name || agent.name}</h1>
          <StatusBadge status={agent.status} />
        </div>
        {agent.description && <p className="text-zinc-600 dark:text-zinc-400">{agent.description}</p>}
      </header>

      <section className="flex flex-col gap-1 text-sm">
        <h2 className="text-lg font-medium">Details</h2>
        <p>Provider: {agent.provider}</p>
        <p>
          Name: <span className="font-mono">{agent.name}</span>
        </p>
        <p>Version: {agent.version ?? "unknown"}</p>
        <p>
          Capabilities:{" "}
          {caps.length === 0 ? "none announced" : caps.map(([k, v]) => (v === true ? k : `${k}: ${v}`)).join(", ")}
        </p>
        <p>Last seen: {when(agent.last_seen_at)}</p>
        <p>Last active: {when(agent.last_active_at)}</p>
        <p>
          Runtime: {runtime ? runtime.name : <span className="font-mono">{agent.runtime_id}</span>}
          {runtime?.revoked && <span className="ml-2 text-red-600">revoked</span>}
        </p>
        <p className="text-zinc-500">
          {agent.status === "busy"
            ? "Running an execution now."
            : "No execution running. Execution and session details appear here once the API exposes them."}
        </p>
      </section>

      <Suspense fallback={<p className="text-zinc-500">Loading project access…</p>}>
        <ProjectAccess workspaceId={workspaceId} agentId={agent.id} />
      </Suspense>

      <section className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Labels</h2>
        <p className="text-sm text-zinc-500">
          Only the owner of the agent&apos;s runtime can change these. The API enforces it.
        </p>
        <EditForm agent={agent} />
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-lg font-medium">Revoke</h2>
        <p className="text-sm text-zinc-500">
          Removing the agent deletes its project grants. If its runtime still announces it, it comes back with no grants.
        </p>
        <RemoveButton workspaceId={workspaceId} agentId={agent.id} />
      </section>
    </div>
  );
}

async function ProjectAccess({ workspaceId, agentId }: { workspaceId: string; agentId: string }) {
  const projects = (await listProjects(workspaceId)) ?? [];
  const granted = await Promise.all(
    projects.map(async (p) =>
      (await listAgents(workspaceId, { project_id: p.id })).some((a) => a.id === agentId) ? p : null,
    ),
  );
  const withAccess = granted.filter((p) => p !== null);
  return (
    <section className="flex flex-col gap-2">
      <h2 className="text-lg font-medium">Project access</h2>
      {withAccess.length === 0 ? (
        <p className="text-sm text-zinc-500">No granted access to any project you can see.</p>
      ) : (
        <ul className="list-disc pl-5">
          {withAccess.map((p) => (
            <li key={p.id}>
              <Link href={`/workspaces/${workspaceId}/projects/${p.id}`} className="underline">
                {p.name}
              </Link>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
