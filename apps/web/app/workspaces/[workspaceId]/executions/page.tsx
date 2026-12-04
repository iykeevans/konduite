import { Suspense } from "react";
import Link from "next/link";
import { ExecutionList } from "@/components/executions/execution-list";
import {
  executionStatuses,
  listAgentOptions,
  listExecutions,
  type ExecutionFilters,
} from "@/lib/api/executions";

export default function ExecutionsPage({ params, searchParams }: PageProps<"/workspaces/[workspaceId]/executions">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading executions…</p>}>
        {Promise.all([params, searchParams]).then(([{ workspaceId }, sp]) => (
          <Executions
            workspaceId={workspaceId}
            filters={{
              agent_id: typeof sp.agent_id === "string" ? sp.agent_id : undefined,
              status: typeof sp.status === "string" ? sp.status : undefined,
            }}
          />
        ))}
      </Suspense>
    </main>
  );
}

async function Executions({ workspaceId, filters }: { workspaceId: string; filters: ExecutionFilters }) {
  const [{ executions, available }, agents] = await Promise.all([
    listExecutions(workspaceId, filters),
    listAgentOptions(workspaceId),
  ]);
  const agentLabels = Object.fromEntries(agents.map((a) => [a.id, a.label]));

  return (
    <div className="flex w-full max-w-2xl flex-col gap-4">
      <Link href={`/workspaces/${workspaceId}`} className="text-sm underline">
        Back to workspace
      </Link>
      <h1 className="text-2xl font-semibold">Executions</h1>
      <form className="flex flex-wrap items-end gap-3 text-sm">
        <label className="flex flex-col gap-1">
          Agent
          <select name="agent_id" defaultValue={filters.agent_id ?? ""} className="rounded border px-2 py-1">
            <option value="">All agents</option>
            {agents.map((a) => (
              <option key={a.id} value={a.id}>
                {a.label}
              </option>
            ))}
          </select>
        </label>
        <label className="flex flex-col gap-1">
          State
          <select name="status" defaultValue={filters.status ?? ""} className="rounded border px-2 py-1">
            <option value="">All states</option>
            {executionStatuses.map((s) => (
              <option key={s} value={s}>
                {s.replace("_", " ")}
              </option>
            ))}
          </select>
        </label>
        <button type="submit" className="rounded border px-3 py-1">
          Filter
        </button>
      </form>
      {!available ? (
        <p className="text-sm text-zinc-500">
          Execution monitoring is not available yet. It starts working once the backend serves executions.
        </p>
      ) : (
        <ExecutionList workspaceId={workspaceId} executions={executions} agentLabels={agentLabels} />
      )}
    </div>
  );
}
