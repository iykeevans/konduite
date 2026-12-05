package approvals

// Settle applies a move to status to on a request in status from. A request
// already in to is unchanged, so a repeated decision is safe. Only a pending
// request takes a new status; anything else is ErrNotPending.
func Settle(from, to Status) (changed bool, err error) {
	if from == to {
		return false, nil
	}
	if from != StatusPending {
		return false, ErrNotPending
	}
	return true, nil
}
