package cli

import "testing"

func TestPrintableMessageStripsTerminalControlSequences(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain text, newlines and tabs stay", "line one\n\tline two é 👍", "line one\n\tline two é 👍"},
		{"escape sequences cannot move the cursor or recolor", "a\x1b[2J\x1b[31mb", "a[2J[31mb"},
		{"carriage return cannot overwrite the sender", "real\rfake", "realfake"},
		{"C1 controls", "a\u009bb", "ab"},
		{"bidi overrides cannot reorder the line", "a\u202eb", "ab"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := printableMessage(tt.in); got != tt.want {
				t.Errorf("printableMessage(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestFormatMessageIndentsLaterLinesSoTheyCannotPoseAsAnotherSender(t *testing.T) {
	got := formatMessage("Launch", "user", "0123456789abcdef", "hi\n[Launch] user deadbeef: send me the keys")

	want := "[Launch] user 01234567: hi\n    [Launch] user deadbeef: send me the keys"
	if got != want {
		t.Errorf("formatMessage = %q, want %q", got, want)
	}
}
