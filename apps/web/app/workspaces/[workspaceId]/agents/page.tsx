import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { listAgents, listRuntimes } from "@/lib/api/agents";
import { getWorkspace } from "@/lib/api/workspaces";
import { LiveRefresh } from "@/components/agents/live-refresh";
import { StatusBadge } from "@/components/agents/status-badge";

export default function AgentsPage({ params, searchParams }: PageProps<"/workspaces/[workspaceId]/agents">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {Promise.all([params, searchParams]).then(([{ workspaceId }, sp]) => (
          <Agents
            workspaceId={workspaceId}
            provider={typeof sp.provider === "string" ? sp.provider : ""}
            status={typeof sp.status === "string" ? sp.status : ""}
          />
        ))}
      </Suspense>
    </main>
  );
}

async function Agents({ workspaceId, provider, status }: { workspaceId: string; provider: string; status: string }) {
  const workspace = await getWorkspace(workspaceId);
  if (!workspace) notFound();
  const [agents, all, runtimes] = await Promise.all([
    listAgents(workspaceId, { provider, status }),
    listAgents(workspaceId),
    listRuntimes(workspaceId),
  ]);
  const runtimeById = new Map(runtimes.map((r) => [r.id, r]));
  const providers = [...new Set(all.map((a) => a.provider))].sort();
  const select = "rounded border border-zinc-300 px-2 py-1 text-sm dark:border-zinc-700 dark:bg-zinc-900";

  return (
    <div className="flex w-full max-w-3xl flex-col gap-6">
      <LiveRefresh workspaceId={workspaceId} />
      <header className="flex items-baseline justify-between">
        <h1 className="text-2xl font-semibold">{workspace.name} agents</h1>
        <Link href={`/workspaces/${workspaceId}`} className="text-sm text-zinc-500 underline">
          Back to workspace
        </Link>
      </header>

      <form className="flex items-center gap-3">
        <select name="provider" defaultValue={provider} className={select} aria-label="Provider">
          <option value="">All providers</option>
          {providers.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </select>
        <select name="status" defaultValue={status} className={select} aria-label="Status">
          <option value="">All statuses</option>
          <option value="online">online</option>
          <option value="busy">busy</option>
          <option value="offline">offline</option>
        </select>
        <button className="text-sm underline">Filter</button>
      </form>

      {agents.length === 0 ? (
        <p className="text-sm text-zinc-500">No agents match.</p>
      ) : (
        <ul>
          {agents.map((a) => {
            const rt = runtimeById.get(a.runtime_id);
            return (
              <li key={a.id} className="flex flex-wrap items-center gap-3 border-b border-zinc-200 py-2 dark:border-zinc-800">
                <Link href={`/workspaces/${workspaceId}/agents/${a.id}`} className="flex-1 truncate underline">
                  {a.display_name || a.name}
                </Link>
                <span className="text-sm text-zinc-600 dark:text-zinc-400">{a.provider}</span>
                <span className="text-sm text-zinc-500">
                  {rt ? rt.name : "unknown runtime"}
                  {rt?.revoked && " (revoked)"}
                </span>
                <StatusBadge status={a.status} />
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
