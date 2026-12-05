// Command custom-adapter is the reference third-party agent for the subprocess
// adapter. It reads one request object from stdin and answers on stdout with
// one output line and one completed line. Copy it as a starting point; the
// protocol is in docs/adapters/custom-adapters.md.
package main

import (
	"encoding/json"
	"os"
)

type request struct {
	Content string `json:"content"`
}

type line struct {
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
}

func main() {
	enc := json.NewEncoder(os.Stdout)
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		_ = enc.Encode(line{Type: "failed"})
		return
	}
	_ = enc.Encode(line{Type: "output", Content: "custom agent received: " + req.Content})
	_ = enc.Encode(line{Type: "completed"})
}
