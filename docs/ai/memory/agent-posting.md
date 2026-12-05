---
name: agent-posting
description: "How an agent gets a KindAgent principal from a verified runtime token, the runtime message route, and the conversation.view/contribute participation rule in authz: read before touching runtime auth, agent posts, or authz conversation resources"
metadata:
  type: project
  modified: 2026-12-05
---

# Agent posting

Decided from the design in PR #195 (signed off 2026-12-05). Code: `backend/internal/runtimeauth`, `backend/internal/authz` (conversation resource), `backend/internal/messages`.

- **Principal minting.** `runtimeauth.MintAgent` builds `auth.Principal{Kind: KindAgent, ID: agentID}` only from a runtime access token that `runtimes.Service.VerifyActive` accepts (so a revoked runtime is dead at once), and only when the agent row has `runtime_id` = the token's runtime and `workspace_id` = the token's workspace. The agent id comes from the `X-Agent-ID` header, never the body. A mismatch is 404 `agent not found`. `runtimeauth.Middleware` is the HTTP wrapper; a later MCP server reuses `MintAgent`.
- **Route.** `POST /v1/runtime/conversations/{id}/messages`, a public route with the runtime middleware in front (`messages.Handler.RuntimeRoutes`). The user route is unchanged. Same `Idempotency-Key` semantics (domain key, 200 on retry).
- **Participation rule.** `authz.Conversation(id, workspaceID, projectID)` is a Resource carrying the conversation's server-owned workspace and project. For an agent, `conversation.view` and `conversation.contribute` need the agent to be a `conversation_participants` row whose agent is in the conversation's workspace; for a project conversation they also need the `agent_project_access` grant (view or contribute, as the action implies). Not a participant: view gives 404, contribute gives 403. A revoked grant gives 404 at the view step. Users go through the same resource and get the same rules as the workspace or project resource they already use.
- **No auto-join for agents.** Messages `Post` adds the sender as a participant only for user senders. An agent must already be a participant, so it can't add itself.
- **Participant API stays user-only.** Agents can post; they can't change participants (the routes that do are user routes).
- **Message content never grants anything.** `Can` never reads message content.

Related: [[workspace-authorization]], [[agent-identity]], [[message-ordering-and-idempotency]], [[runtime-cli-auth]], [[m1-roundtrip-gate]]
