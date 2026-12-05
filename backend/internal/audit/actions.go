package audit

// Registered audit kinds. Write rejects anything else.
const (
	WorkspaceCreated = "workspace.created"
	WorkspaceUpdated = "workspace.updated"

	MemberRoleChanged = "member.role_changed"
	MemberRemoved     = "member.removed"
	MemberJoined      = "member.joined"

	InvitationCreated = "invitation.created"
	InvitationRevoked = "invitation.revoked"

	ProjectCreated           = "project.created"
	ProjectUpdated           = "project.updated"
	ProjectMemberAdded       = "project.member_added"
	ProjectMemberRoleChanged = "project.member_role_changed"
	ProjectMemberRemoved     = "project.member_removed"

	TaskCreated = "task.created"
	TaskUpdated = "task.updated"

	BlockerRaised   = "blocker.raised"
	BlockerResolved = "blocker.resolved"

	DecisionCreated  = "decision.created"
	DecisionResolved = "decision.resolved"

	AgentCreated = "agent.created"
	AgentUpdated = "agent.updated"
	AgentDeleted = "agent.deleted"

	RuntimeRegistered = "runtime.registered"
	RuntimeRevoked    = "runtime.revoked"

	IntegrationConnected      = "integration.connected"
	IntegrationDisconnected   = "integration.disconnected"
	IntegrationRevoked        = "integration.revoked"
	IntegrationMappingCreated = "integration.mapping_created"
	IntegrationMappingUpdated = "integration.mapping_updated"
	IntegrationMappingDeleted = "integration.mapping_deleted"
)

// Conversations and their participants.
const (
	ConversationCreated            = "conversation.created"
	ConversationParticipantAdded   = "conversation.participant_added"
	ConversationParticipantRemoved = "conversation.participant_removed"
)

// Agent grants on a project (AGENT-005).
const (
	ProjectAgentGranted            = "project.agent_granted"
	ProjectAgentPermissionsChanged = "project.agent_permissions_changed"
	ProjectAgentRevoked            = "project.agent_revoked"
)

// Platform-scope actions: written with WritePlatform, no workspace.
const (
	DeadLetterReplayed = "deadletter.replayed"
)

// Approval decisions (SEC-006, COL-005) are written with the status change.
// The execution kinds are reserved and nothing emits them yet.
const (
	ApprovalRequested  = "approval.requested"
	ApprovalGranted    = "approval.granted"
	ApprovalDenied     = "approval.denied"
	ApprovalCancelled  = "approval.cancelled"
	ApprovalExpired    = "approval.expired"
	ExecutionStarted   = "execution.started"
	ExecutionCompleted = "execution.completed"
	ExecutionCancelled = "execution.cancelled"
)

var registered = func() map[string]bool {
	m := map[string]bool{}
	for _, a := range All() {
		m[a] = true
	}
	return m
}()

// Registered reports whether action is a known audit kind.
func Registered(action string) bool { return registered[action] }

// All lists every registered action, emitted or reserved.
func All() []string {
	return []string{
		WorkspaceCreated, WorkspaceUpdated, MemberRoleChanged, MemberRemoved, MemberJoined,
		InvitationCreated, InvitationRevoked, ProjectCreated, ProjectUpdated,
		ProjectMemberAdded, ProjectMemberRoleChanged, ProjectMemberRemoved,
		TaskCreated, TaskUpdated, BlockerRaised, BlockerResolved, DecisionCreated, DecisionResolved,
		AgentCreated, AgentUpdated, AgentDeleted, RuntimeRegistered, RuntimeRevoked,
		IntegrationConnected, IntegrationDisconnected, IntegrationRevoked, IntegrationMappingCreated,
		IntegrationMappingUpdated, IntegrationMappingDeleted,
		ProjectAgentGranted, ProjectAgentPermissionsChanged, ProjectAgentRevoked, ApprovalRequested, ApprovalGranted, ApprovalDenied,
		ApprovalCancelled, ApprovalExpired,
		ExecutionStarted, ExecutionCompleted, ExecutionCancelled,
		ConversationCreated, ConversationParticipantAdded, ConversationParticipantRemoved,
		DeadLetterReplayed,
	}
}
