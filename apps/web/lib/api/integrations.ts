import { api, type ApiError } from "./client";

export type IntegrationStatus = "healthy" | "degraded" | "revoked";

export type Integration = {
  id: string;
  provider: string;
  external_name: string;
  status: IntegrationStatus;
  created_at: string;
  revoked_at: string | null;
  last_event_at: string | null;
  last_error_at: string | null;
  last_error_code: string | null;
};

export type IntegrationsResult = { ok: true; data: Integration[] } | { ok: false; error: ApiError };

// The API decides who may see integrations; a refusal comes back as a result
// for the page to show, not as a thrown error.
export async function listIntegrations(workspaceId: string): Promise<IntegrationsResult> {
  const res = await api<Integration[]>(`/integrations?workspace_id=${encodeURIComponent(workspaceId)}`);
  if (res.ok) return { ok: true, data: res.data };
  if (res.status === 403 || res.status === 404) return { ok: false, error: res.error };
  throw new Error(res.error.message);
}
