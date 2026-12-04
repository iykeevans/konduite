package agents

// DeriveStatus is the status an agent shows: offline when its runtime is not
// connected, busy when it has a running execution, online otherwise. The
// stored status column only records whether the runtime announced the agent;
// busy is never stored, so a re-announce cannot reset it.
func DeriveStatus(connected bool, runningExecutions int) Status {
	switch {
	case !connected:
		return StatusOffline
	case runningExecutions > 0:
		return StatusBusy
	default:
		return StatusOnline
	}
}
