package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
)

func newSessionsCmd(configPath func() (string, error), client func(*cobra.Command) auth.Client) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Inspect the agent sessions the server has for this runtime",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List the most recently active sessions on this runtime",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := configPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			sessions, err := client(cmd).Sessions(cmd.Context(), cfg)
			if err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
			out := cmd.OutOrStdout()
			if len(sessions) == 0 {
				_, err = fmt.Fprintln(out, "no sessions yet (an agent's adapter reports them while the runtime is connected)")
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "AGENT\tSESSION\tSTATUS\tLAST ACTIVITY\tTITLE")
			for _, s := range sessions {
				title := "-"
				if s.Title != nil {
					title = printable(*s.Title)
				}
				_, _ = fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%s\t%s\n",
					printable(s.AgentProvider), printable(s.AgentName), printable(s.ProviderSessionID), s.Status, s.LastActivityAt, title)
			}
			return tw.Flush()
		},
	}
	cmd.AddCommand(list)
	return cmd
}

// printable replaces control characters, which session text from local
// provider files could use to drive the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
