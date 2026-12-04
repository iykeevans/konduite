import type { AgentStatus } from "@/lib/api/agents";

const styles: Record<AgentStatus, string> = {
  online: "bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-100",
  busy: "bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-100",
  offline: "bg-zinc-200 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300",
};

export function StatusBadge({ status }: { status: AgentStatus }) {
  return <span className={`rounded px-2 py-0.5 text-xs font-medium ${styles[status]}`}>{status}</span>;
}
