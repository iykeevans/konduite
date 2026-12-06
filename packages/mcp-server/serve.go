package mcpserver

import (
	"context"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Serve runs the MCP server over newline-delimited JSON-RPC on in and out, as
// MCP stdio does, until in reaches EOF or ctx ends. Nothing but protocol
// messages may be written to out; log elsewhere.
func Serve(ctx context.Context, c *Client, version string, in io.Reader, out io.Writer, opts ...Option) error {
	return New(c, version, opts...).Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
