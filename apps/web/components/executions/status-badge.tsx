import type { ExecutionStatus } from "@/lib/api/execution-types";

const styles: Record<ExecutionStatus, string> = {
  awaiting_approval: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  approved: "bg-sky-100 text-sky-900 dark:bg-sky-900/40 dark:text-sky-200",
  running: "bg-blue-100 text-blue-900 dark:bg-blue-900/40 dark:text-blue-200",
  succeeded: "bg-green-100 text-green-900 dark:bg-green-900/40 dark:text-green-200",
  failed: "bg-red-100 text-red-900 dark:bg-red-900/40 dark:text-red-200",
  rejected: "bg-zinc-200 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200",
  cancelled: "bg-zinc-200 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200",
};

export function StatusBadge({ status }: { status: ExecutionStatus }) {
  return (
    <span className={`rounded px-2 py-0.5 text-xs font-medium ${styles[status] ?? styles.cancelled}`}>
      {status.replace("_", " ")}
    </span>
  );
}
