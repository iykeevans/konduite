import type { IntegrationStatus } from "@/lib/api/integrations";

const styles: Record<IntegrationStatus, string> = {
  healthy: "bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-100",
  degraded: "bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-100",
  revoked: "bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-100",
};

export function IntegrationStatusBadge({ status }: { status: IntegrationStatus }) {
  return <span className={`rounded px-2 py-0.5 text-xs font-medium ${styles[status]}`}>{status}</span>;
}
