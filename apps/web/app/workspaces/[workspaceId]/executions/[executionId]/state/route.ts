import { getExecution, listExecutionEvents } from "@/lib/api/executions";

// Lets the detail page refetch after a socket hint. It proxies the API with
// the caller's session, so the API's authorization decides what is returned.
export async function GET(_: Request, ctx: RouteContext<"/workspaces/[workspaceId]/executions/[executionId]/state">) {
  const { workspaceId, executionId } = await ctx.params;
  const execution = await getExecution(executionId);
  if (!execution || execution.workspace_id !== workspaceId) return new Response(null, { status: 404 });
  const events = await listExecutionEvents(executionId);
  return Response.json({ execution, events }, { headers: { "Cache-Control": "no-store" } });
}
