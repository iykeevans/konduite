package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
)

func newApprovalsCmd(configPath func() (string, error), client func(*cobra.Command) auth.Client) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "approvals",
		Short: "List and decide the runs waiting for approval on this machine's agents",
		Long: "Runs on this machine's agents wait for approval before they start (ADR-009). The\n" +
			"decision is made on the server with this runtime's credential, so it needs the user\n" +
			"who registered the runtime to be a workspace owner or admin. A decision reaches the\n" +
			"machine when agenthub start is connected; until then the run stays held.",
	}
	loadConfig := func() (config.Config, error) {
		path, err := configPath()
		if err != nil {
			return config.Config{}, err
		}
		return config.Load(path)
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List the runs waiting for approval",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			runs, err := client(cmd).Approvals(cmd.Context(), cfg)
			if err != nil {
				return fmt.Errorf("list approvals: %w", err)
			}
			out := cmd.OutOrStdout()
			if len(runs) == 0 {
				_, err = fmt.Fprintln(out, "no runs are waiting for approval")
				return err
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "EXECUTION\tMESSAGE\tAGENT\tREQUESTED")
			for _, r := range runs {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.MessageID, r.AgentID, r.CreatedAt)
			}
			return tw.Flush()
		},
	}

	decide := func(use, short string, approve bool) *cobra.Command {
		verb := "denied"
		if approve {
			verb = "approved"
		}
		return &cobra.Command{
			Use:   use + " <execution-id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := loadConfig()
				if err != nil {
					return err
				}
				r, err := client(cmd).Decide(cmd.Context(), cfg, args[0], approve)
				if err != nil {
					return fmt.Errorf("%s execution: %w", use, err)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s execution %s (now %s)\n", verb, r.ID, r.Status)
				return err
			},
		}
	}

	cmd.AddCommand(list,
		decide("approve", "Approve a run so it starts on this machine", true),
		decide("deny", "Deny a run so it is dropped without running", false))
	return cmd
}
