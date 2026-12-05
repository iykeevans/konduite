export type DashboardEvent = {
  id: string;
  type: string;
  version: number;
  occurred_at: string;
  workspace_id: string;
  project_id?: string;
  correlation_id: string;
  data: Record<string, unknown>;
};

export function dashboardSocketUrl(base: string | undefined): string | undefined {
  if (!base) return undefined;
  return `${base.replace(/\/$/, "")}/api/v1/ws`;
}

export function backoffDelay(attempt: number): number {
  return Math.min(30_000, 1000 * 2 ** attempt);
}
