package execution

import (
	"context"
	"strings"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// MaxSummaryRunes caps a summary message, result included.
const MaxSummaryRunes = 2000

const postTimeout = 30 * time.Second

// summaryText is the message for a run that reached status. Only a succeeded
// run carries a result. A failed run never does, because adapter errors and
// partial output may hold material the conversation should not see.
func summaryText(status contracts.ExecutionStatusStatus, result string) string {
	switch status {
	case contracts.ExecutionStatusStatusSucceeded:
		result = strings.TrimSpace(result)
		if result == "" {
			return "Succeeded."
		}
		const head = "Succeeded: "
		return head + truncateRunes(result, MaxSummaryRunes-len([]rune(head)))
	case contracts.ExecutionStatusStatusCancelled:
		return "Cancelled."
	default:
		return "Failed."
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// summarize posts the run's one summary. It runs after the final status
// report, so a post that fails never holds up the report.
func (d *Dispatcher) summarize(in adapters.AgentInput, status contracts.ExecutionStatusStatus, result string) {
	if d.opts.Post == nil || in.ConversationID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.runContext()), postTimeout)
	defer cancel()
	if err := d.opts.Post(ctx, in, summaryText(status, result), reportID(in.DeliveryID, status)); err != nil {
		d.opts.Logger.Warn("run summary not posted", "delivery_id", in.DeliveryID, "message_id", in.MessageID, "error", err)
	}
}
