package approvals

import (
	"encoding/json"
	"regexp"
	"sort"

	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Kind is one type of action an approval can be requested for. Adding a kind
// means one entry here; the database accepts any kind name.
type Kind struct {
	Name string
	// Approver is the action a principal needs to decide a request of this
	// kind. It is checked against the request's workspace.
	Approver authz.Action
}

// kinds is the registry. Both kinds need an owner or admin: the requested
// action is run by the requester after the decision, never by Konduite.
var kinds = map[string]Kind{
	"external_action": {Name: "external_action", Approver: authz.ActionDecideApproval},
	"data_export":     {Name: "data_export", Approver: authz.ActionDecideApproval},
}

// Lookup returns the registered kind named name.
func Lookup(name string) (Kind, bool) {
	k, ok := kinds[name]
	return k, ok
}

// Kinds lists the registered kind names in order.
func Kinds() []string {
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Payload limits. They describe the requested action as a few structured
// fields. Message or agent text does not belong here, and nothing in the
// payload grants approval.
const (
	maxPayloadKeys       = 16
	maxPayloadValueBytes = 256
	// maxPayloadBytes is the jsonb size the database also checks (2 KiB).
	maxPayloadBytes = 2048
)

var payloadKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidatePayload returns the field errors for payload, or nil when it is
// within the limits. The size check counts the bytes jsonb will store: it
// adds a space after every colon and comma, so the check adds two bytes per
// field to the Go encoding to stay below the database limit.
func ValidatePayload(payload map[string]string) map[string]string {
	fields := map[string]string{}
	if len(payload) > maxPayloadKeys {
		fields["payload"] = "must have at most 16 fields"
		return fields
	}
	for k, v := range payload {
		if !payloadKey.MatchString(k) {
			fields["payload"] = "keys must be lowercase letters, digits and underscores, starting with a letter"
		}
		if len(v) > maxPayloadValueBytes {
			fields["payload"] = "values must be at most 256 bytes"
		}
	}
	if len(fields) > 0 {
		return fields
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		fields["payload"] = "must be a flat object of strings"
		return fields
	}
	if len(raw)+2*len(payload)+2 > maxPayloadBytes {
		fields["payload"] = "must be at most 2048 bytes"
	}
	return fields
}
