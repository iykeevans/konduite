import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { listIntegrations, type Integration } from "@/lib/api/integrations";
import { getWorkspace } from "@/lib/api/workspaces";
import { IntegrationStatusBadge } from "@/components/integrations/status-badge";

export default function IntegrationsPage({ params }: PageProps<"/workspaces/[workspaceId]/integrations">) {
  return (
    <main className="flex flex-1 flex-col items-center gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId }) => (
          <Integrations workspaceId={workspaceId} />
        ))}
      </Suspense>
    </main>
  );
}

function when(iso: string | null) {
  return iso ? new Date(iso).toISOString().replace("T", " ").slice(0, 16) + " UTC" : "never";
}

function detail(i: Integration) {
  if (i.status === "revoked") return `Revoked ${when(i.revoked_at)}. Reinstall to restore it.`;
  if (i.status === "degraded") return `Last error ${when(i.last_error_at)} (${i.last_error_code ?? "unknown"}).`;
  return null;
}

async function Integrations({ workspaceId }: { workspaceId: string }) {
  const workspace = await getWorkspace(workspaceId);
  if (!workspace) notFound();
  const result = await listIntegrations(workspaceId);

  return (
    <div className="flex w-full max-w-3xl flex-col gap-6">
      <header className="flex items-baseline justify-between">
        <h1 className="text-2xl font-semibold">{workspace.name} integrations</h1>
        <Link href={`/workspaces/${workspaceId}`} className="text-sm text-zinc-500 underline">
          Back to workspace
        </Link>
      </header>

      {!result.ok ? (
        <p role="alert" className="text-sm text-zinc-600 dark:text-zinc-400">
          {result.error.message}
        </p>
      ) : result.data.length === 0 ? (
        <p className="text-sm text-zinc-500">No integrations installed.</p>
      ) : (
        <ul>
          {result.data.map((i) => (
            <li key={i.id} className="flex flex-col gap-1 border-b border-zinc-200 py-3 dark:border-zinc-800">
              <div className="flex items-center gap-3">
                <span className="flex-1 truncate font-medium">{i.external_name}</span>
                <span className="text-sm text-zinc-600 dark:text-zinc-400">{i.provider}</span>
                <IntegrationStatusBadge status={i.status} />
              </div>
              <p className="text-sm text-zinc-500">Last event: {when(i.last_event_at)}</p>
              {detail(i) && <p className="text-sm text-zinc-600 dark:text-zinc-400">{detail(i)}</p>}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
