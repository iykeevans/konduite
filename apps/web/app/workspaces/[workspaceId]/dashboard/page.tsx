import { Suspense } from "react";
import Link from "next/link";
import { notFound } from "next/navigation";
import { getWorkspace } from "@/lib/api/workspaces";
import { listProjects } from "@/lib/api/projects";
import {
  listAgents,
  listLatestMessages,
  listOpenBlockers,
  listRecentConversations,
  listRuntimes,
  type Message,
} from "@/lib/api/dashboard";
import { Card, Empty } from "@/components/dashboard/card";
import { LiveRefresh } from "@/components/dashboard/live-refresh";
import { wsTicketAction } from "./actions";

export default function DashboardPage({ params }: PageProps<"/workspaces/[workspaceId]/dashboard">) {
  return (
    <main className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-6 p-8">
      <Suspense fallback={<p className="text-zinc-500">Loading…</p>}>
        {params.then(({ workspaceId }) => (
          <Dashboard id={workspaceId} />
        ))}
      </Suspense>
    </main>
  );
}

async function Dashboard({ id }: { id: string }) {
  const workspace = await getWorkspace(id);
  if (!workspace) notFound();

  const [agents, runtimes, conversations, projects] = await Promise.all([
    listAgents(id),
    listRuntimes(id),
    listRecentConversations(id, 5),
    listProjects(id),
  ]);
  const [messageGroups, blockerGroups] = await Promise.all([
    Promise.all(conversations.map((c) => listLatestMessages(c, 3))),
    Promise.all((projects ?? []).map((p) => listOpenBlockers(p.id))),
  ]);
  const projectName = new Map((projects ?? []).map((p) => [p.id, p.name]));
  const conversationTitle = new Map(conversations.map((c) => [c.id, c.title || "Untitled conversation"]));
  const messages: Message[] = messageGroups
    .flat()
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .slice(0, 8);
  const blockers = blockerGroups.flat().sort((a, b) => b.created_at.localeCompare(a.created_at));
  const activeAgents = agents.filter((a) => a.status !== "offline");
  const liveRuntimes = runtimes.filter((r) => !r.revoked);

  return (
    <>
      <LiveRefresh workspaceId={id} getTicket={wsTicketAction} />
      <header className="flex items-baseline justify-between">
        <h1 className="text-2xl font-semibold">{workspace.name}</h1>
        <Link href={`/workspaces/${id}`} className="text-sm underline">
          Workspace
        </Link>
      </header>
      <div className="grid gap-4 md:grid-cols-2">
        <Card title="Active agents" count={activeAgents.length}>
          {activeAgents.length === 0 ? (
            <Empty>No agents online.</Empty>
          ) : (
            <ul className="flex flex-col gap-1 text-sm">
              {activeAgents.map((a) => (
                <li key={a.id} className="flex justify-between">
                  <span>{a.display_name || a.name}</span>
                  <span className="text-zinc-500">
                    {a.provider} · {a.status}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card title="Runtimes" count={liveRuntimes.length}>
          {liveRuntimes.length === 0 ? (
            <Empty>No runtimes registered.</Empty>
          ) : (
            <ul className="flex flex-col gap-1 text-sm">
              {liveRuntimes.map((r) => (
                <li key={r.id} className="flex justify-between">
                  <span>{r.name}</span>
                  <span className="text-zinc-500">
                    {r.credential_last_used_at
                      ? `last seen ${new Date(r.credential_last_used_at).toLocaleString()}`
                      : "never connected"}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card title="Recent messages" count={messages.length}>
          {messages.length === 0 ? (
            <Empty>No messages yet.</Empty>
          ) : (
            <ul className="flex flex-col gap-2 text-sm">
              {messages.map((m) => (
                <li key={m.id} className="flex flex-col">
                  <span className="text-xs text-zinc-500">
                    {conversationTitle.get(m.conversation_id)} · {m.sender.type} ·{" "}
                    {new Date(m.created_at).toLocaleString()}
                  </span>
                  <span className="line-clamp-2">{m.content}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card title="Open blockers" count={blockers.length}>
          {blockers.length === 0 ? (
            <Empty>No open blockers.</Empty>
          ) : (
            <ul className="flex flex-col gap-1 text-sm">
              {blockers.map((b) => (
                <li key={b.id} className="flex justify-between gap-4">
                  <span>{b.title}</span>
                  <span className="text-zinc-500">{projectName.get(b.project_id)}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card title="Running executions">
          <Empty>Executions are not available from the API yet.</Empty>
        </Card>
        <Card title="Pending approvals">
          <Empty>Approvals are not available from the API yet.</Empty>
        </Card>
      </div>
    </>
  );
}
