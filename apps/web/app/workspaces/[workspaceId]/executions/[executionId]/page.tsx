import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ExecutionDetail } from "@/components/executions/execution-detail";
import { getExecution, getRunOutput, listExecutionEvents } from "@/lib/api/executions";

export default function ExecutionPage({ params }: PageProps<"/workspaces/[workspaceId]/executions/[executionId]">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading execution…</p>}>
        {params.then(({ workspaceId, executionId }) => (
          <Execution workspaceId={workspaceId} id={executionId} />
        ))}
      </Suspense>
    </main>
  );
}

async function Execution({ workspaceId, id }: { workspaceId: string; id: string }) {
  const execution = await getExecution(id);
  if (!execution || execution.workspace_id !== workspaceId) notFound();
  const [{ events, truncated }, output] = await Promise.all([listExecutionEvents(id), getRunOutput(execution)]);

  return (
    <div className="flex w-full max-w-2xl flex-col gap-4">
      <Link href={`/workspaces/${workspaceId}/executions`} className="text-sm underline">
        Back to executions
      </Link>
      <h1 className="text-2xl font-semibold">Execution</h1>
      <p className="font-mono text-xs text-zinc-500">{execution.id}</p>
      <ExecutionDetail workspaceId={workspaceId} execution={execution} events={events} truncated={truncated} output={output} />
    </div>
  );
}
