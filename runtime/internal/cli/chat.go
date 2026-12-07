package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/iykeevans/konduite/packages/chat"
	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
)

// chatClient builds a client that acts as the person who ran agenthub login.
func chatClient(cmd *cobra.Command, configPath func() (string, error), client func(*cobra.Command) auth.Client) (*chat.Client, config.Config, error) {
	path, err := configPath()
	if err != nil {
		return nil, config.Config{}, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, config.Config{}, err
	}
	c := client(cmd)
	if ok, err := c.LoggedIn(cfg); err != nil {
		return nil, config.Config{}, err
	} else if !ok {
		return nil, config.Config{}, auth.ErrNotLoggedIn
	}
	tokens := &tokenCache{fetch: func(ctx context.Context) (string, error) { return c.AccessToken(ctx, cfg) }}
	return &chat.Client{BaseURL: cfg.ServerURL, Token: tokens.get, HTTP: c.HTTP}, cfg, nil
}

func newChatCmd(configPath func() (string, error), client func(*cobra.Command) auth.Client) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Read and send conversation messages as yourself",
		Long: "Chat in your workspace's conversations as the user who ran agenthub login, using\n" +
			"this machine's credential.",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List your conversations",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := chatClient(cmd, configPath, client)
			if err != nil {
				return err
			}
			conversations, err := c.Conversations(cmd.Context())
			if err != nil {
				return fmt.Errorf("list conversations: %w", err)
			}
			if len(conversations) == 0 {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "no conversations")
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(tw, "ID\tMESSAGES\tTITLE"); err != nil {
				return err
			}
			for _, conv := range conversations {
				if _, err := fmt.Fprintf(tw, "%s\t%d\t%s\n", conv.ID, conv.LastSeq, oneLine(conv.Title)); err != nil {
					return err
				}
			}
			return tw.Flush()
		},
	}
	send := &cobra.Command{
		Use:   "send <conversation-id> <message>",
		Short: "Send a message",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := chatClient(cmd, configPath, client)
			if err != nil {
				return err
			}
			if _, err := c.Send(cmd.Context(), args[0], args[1]); err != nil {
				return fmt.Errorf("send message: %w", err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "sent")
			return err
		},
	}
	tail := &cobra.Command{
		Use:   "tail [conversation-id]",
		Short: "Print messages from others as they arrive",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := chatClient(cmd, configPath, client)
			if err != nil {
				return err
			}
			var opts chat.SubscribeOptions
			if len(args) == 1 {
				if _, err := c.Conversation(cmd.Context(), args[0]); err != nil {
					return fmt.Errorf("open conversation: %w", err)
				}
				opts.ConversationID = args[0]
			}
			opts.Ready = func() { _, _ = fmt.Fprintln(cmd.ErrOrStderr(), "listening (ctrl-c to stop)") }
			err = c.Subscribe(cmd.Context(), opts, func(in chat.Incoming) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), formatMessage(in.Conversation.Title, in.Message.Sender.Type, in.Message.Sender.ID, in.Message.Content))
			})
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
	cmd.AddCommand(list, send, tail)
	return cmd
}

// printableMessage drops control and format characters from text other people wrote,
// so it cannot drive the terminal. Newlines and tabs stay.
func printableMessage(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (!unicode.IsControl(r) && !unicode.Is(unicode.Bidi_Control, r)) {
			return r
		}
		return -1
	}, s)
}

func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(printableMessage(s))
}

func formatMessage(title, senderType, senderID, content string) string {
	return fmt.Sprintf("[%s] %s %.8s: %s", oneLine(title), oneLine(senderType), oneLine(senderID),
		strings.ReplaceAll(printableMessage(content), "\n", "\n    "))
}
