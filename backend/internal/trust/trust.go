// Package trust says what content from each source may do. Text written by a
// person, an external agent, a runtime or Slack is data: it is stored and shown
// as it is, and it never grants permission or starts an execution. Only the
// platform's own writes are trusted. Modules ask this package which origin
// their content has; they do not decide trust themselves.
package trust

// Origin is where a piece of content came from.
type Origin string

// Origins. Platform is the only trusted origin.
const (
	// Platform is written by the server itself, from no request content.
	Platform Origin = "platform"
	// User is typed by a signed-in person.
	User Origin = "user"
	// Agent is written by an external agent through the platform.
	Agent Origin = "agent"
	// Runtime is sent by a local runtime connector, on behalf of its agents or
	// its own session output.
	Runtime Origin = "runtime"
	// Slack is text from a Slack event or message.
	Slack Origin = "slack"
)

// Untrusted reports whether content from o must be treated as data. Every
// origin but Platform is untrusted, and so is an unknown origin: the rule
// fails closed.
func (o Origin) Untrusted() bool {
	return o != Platform
}

// Limits on free text. Storage and contract schemas enforce the same numbers;
// change them in all three places together.
const (
	// MaxTextChars is the longest message content, in characters.
	MaxTextChars = 65536
	// MaxKeyChars is the longest idempotency key, in characters.
	MaxKeyChars = 255
)
