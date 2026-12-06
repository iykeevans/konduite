package claudecode

import (
	"encoding/json"
	"strings"
)

// streamLine is the subset of one stream-json line the adapter reads. Only
// the fields it maps are decoded, so provider text is never stored.
type streamLine struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	IsError   bool            `json:"is_error"`
	SessionID string          `json:"session_id"`
	Message   json.RawMessage `json:"message"`

	StartupFailure string `json:"startup_failure_reason"`
}

type assistantMessage struct {
	Content []contentBlock `json:"content"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// mapped is what one stream-json line means for the execution.
type mapped struct {
	sessionID string
	text      string
	result    *resultOutcome

	resumeNotFound bool
}

type resultOutcome struct {
	success bool
}

// decodeLine maps one line. ok is false for lines that are not JSON. Unknown
// line types map to nothing.
func decodeLine(line []byte) (mapped, bool) {
	var sl streamLine
	if err := json.Unmarshal(line, &sl); err != nil {
		return mapped{}, false
	}
	var out mapped
	switch sl.Type {
	case "system":
		if sl.Subtype == "init" {
			out.sessionID = sl.SessionID
		}
	case "assistant":
		out.text = assistantText(sl.Message)
	case "result":
		out.result = &resultOutcome{success: sl.Subtype == "success" && !sl.IsError}
		out.resumeNotFound = sl.StartupFailure == "resume_target_not_found"
	}
	return out, true
}

// assistantText joins the text blocks of one assistant turn. Tool use blocks
// produce no output.
func assistantText(raw json.RawMessage) string {
	var msg assistantMessage
	if len(raw) == 0 || json.Unmarshal(raw, &msg) != nil {
		return ""
	}
	var parts []string
	for _, b := range msg.Content {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
