package notifications

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/packages/contracts"
)

func TestTaskAssignedRecipient(t *testing.T) {
	assignee, other := uuid.New(), uuid.New()
	tests := []struct {
		name string
		ev   contracts.TaskAssigned
		want bool
	}{
		{"user assigned by someone else", contracts.TaskAssigned{AssigneeType: contracts.TaskAssignedAssigneeTypeUser, AssigneeID: assignee.String(), AssignedBy: other.String()}, true},
		{"user assigned themselves", contracts.TaskAssigned{AssigneeType: contracts.TaskAssignedAssigneeTypeUser, AssigneeID: assignee.String(), AssignedBy: assignee.String()}, false},
		{"agent has no inbox", contracts.TaskAssigned{AssigneeType: contracts.TaskAssignedAssigneeTypeAgent, AssigneeID: assignee.String(), AssignedBy: other.String()}, false},
		{"agent with a user's id", contracts.TaskAssigned{AssigneeType: contracts.TaskAssignedAssigneeTypeAgent, AssigneeID: other.String(), AssignedBy: other.String()}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := taskAssignedRecipient(tt.ev)
			if err != nil || ok != tt.want {
				t.Fatalf("ok = %v, err = %v, want ok %v", ok, err, tt.want)
			}
			if ok && got != assignee {
				t.Fatalf("recipient = %s, want %s", got, assignee)
			}
		})
	}
}

func TestTaskAssignedRecipientRejectsBadIDs(t *testing.T) {
	_, _, err := taskAssignedRecipient(contracts.TaskAssigned{AssigneeType: contracts.TaskAssignedAssigneeTypeUser, AssigneeID: "nope", AssignedBy: uuid.NewString()})
	if err == nil {
		t.Fatal("want an error for a malformed assignee id")
	}
}
