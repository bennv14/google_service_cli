package chat

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/gerr"
	"github.com/bennv14/google_service_cli/internal/service"
)

// runQuery is the shared body of every message-reading command; adjust applies
// a preset's overrides after the flags have been parsed.
func runQuery(cmd *cobra.Command, d *service.Deps, f *queryFlags, adjust func(*Query)) error {
	if cmd.Flags().Changed("space") && strings.TrimSpace(f.space) == "" {
		return errors.New("--space cannot be empty")
	}
	if cmd.Flags().Changed("thread") && strings.TrimSpace(f.thread) == "" {
		return errors.New("thread reference cannot be empty")
	}
	ctx := cmd.Context()
	q, err := f.query(time.Now())
	if err != nil {
		return err
	}
	q.AccountIndex = accountIndex(d)
	if adjust != nil {
		adjust(&q)
	}
	if q.Thread != "" && q.Space == "" {
		threadSpace, threadName, err := resolveThreadRef(q.Thread, "")
		if err != nil {
			return err
		}
		q.Space = threadSpace
		q.Thread = threadName
	}
	q.skipThreadTitles = !showsThreadTitles(d, f)
	// Scanning every space for mentions is the most expensive thing this tool
	// does; say so while it happens.
	if q.MentionsMe && q.Space == "" {
		q.Progress = cmd.ErrOrStderr()
	}
	e, err := engine(ctx, d, f)
	if err != nil {
		return err
	}
	res, err := e.Run(ctx, q)
	if err != nil {
		return gerr.Friendly(err)
	}
	res.Opts = renderOpts(cmd, f.group, f.links)
	if err := writer(d).Render(res); err != nil {
		return err
	}
	report(cmd, res)
	return nil
}

func messagesCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "messages",
		Short: "Read messages, filtered by time, space, thread, unread state, or mentions",
		Long: `Read messages. Every filter combines freely.

Filters that the API cannot express server-side (mentions) are applied locally,
so --mention-me across every space reads a lot and prints progress to stderr.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQuery(cmd, d, f, nil)
		},
	}
	addQueryFlags(c, f, 50, "")
	addSpaceTypeFlag(c, f)
	return c
}

func unreadCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "unread",
		Short: "Read unread messages across every space (preset for: messages --unread)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQuery(cmd, d, f, func(q *Query) { q.UnreadOnly = true })
		},
	}
	addQueryFlags(c, f, 50, "")
	addSpaceTypeFlag(c, f)
	return c
}

func mentionsCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "mentions",
		Short: "Read messages that mention you (preset for: messages --mention-me --since 7d)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runQuery(cmd, d, f, func(q *Query) { q.MentionsMe = true })
		},
	}
	addQueryFlags(c, f, 50, "7d")
	addSpaceTypeFlag(c, f)
	return c
}

func threadCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "thread <threadId>",
		Short: "Read one thread in full (preset for: messages --thread T --limit 0)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("thread") {
				return errors.New("do not pass --thread to 'chat thread'; pass the thread ID as the positional argument")
			}
			threadRef := strings.TrimSpace(args[0])
			if threadRef == "" {
				return errors.New("thread ID cannot be empty")
			}
			return runQuery(cmd, d, f, func(q *Query) {
				q.Thread = threadRef
			})
		},
	}
	addQueryFlags(c, f, 0, "")
	_ = c.Flags().MarkHidden("thread")
	return c
}

func threadsCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "threads",
		Short: "List threads in a space within a time window",
		Long: `List threads in a space.

The Chat API has no threads.list, so this scans messages in the window and
groups them. --limit therefore cuts the number of threads after grouping and
saves no API calls. The window is scanned in full rather than stopped early,
because stopping early would show only each thread's tail and mislabel it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("thread") {
				return errors.New("do not pass --thread to 'chat threads'; it lists all threads in a space")
			}
			if strings.TrimSpace(f.space) == "" {
				return errors.New("--space cannot be empty")
			}
			return runQuery(cmd, d, f, func(q *Query) {
				q.ThreadLimit, q.Limit = f.limit, 0
			})
		},
	}
	addQueryFlags(c, f, 20, "30d")
	_ = c.Flags().MarkHidden("thread")
	c.Flags().Lookup("limit").Usage = "maximum number of threads (0 = no limit)"
	_ = c.MarkFlagRequired("space")
	return c
}

func spacesCmd(d *service.Deps) *cobra.Command {
	f := &queryFlags{}
	c := &cobra.Command{
		Use:   "spaces",
		Short: "List Chat spaces",
		Long: `List the spaces you belong to.

With --unread, only spaces that currently have unread messages are listed, each
with its unread count. This lists spaces, never messages.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			q, err := f.query(time.Now())
			if err != nil {
				return err
			}
			q.AccountIndex = accountIndex(d)
			e, err := engine(ctx, d, f)
			if err != nil {
				return err
			}
			list, err := e.Spaces(ctx, q)
			if err != nil {
				return gerr.Friendly(err)
			}
			list.Opts = renderOpts(cmd, "", f.links)
			if err := writer(d).Render(list); err != nil {
				return err
			}
			reportWarnings(cmd.ErrOrStderr(), list.Warnings)
			reportSpaceErrors(cmd.ErrOrStderr(), list.Errors)
			fmt.Fprintf(cmd.ErrOrStderr(), "listed %s\n", plural(len(list.Spaces), "space", "spaces"))
			return nil
		},
	}
	addSpaceTypeFlag(c, f)
	c.Flags().BoolVar(&f.unread, "unread", false, "only spaces with unread messages, with counts")
	addLinksFlag(c, &f.links)
	addRefreshNamesFlag(c, f)
	return c
}

func messageCmd(d *service.Deps) *cobra.Command {
	var (
		download     bool
		outputDir    string
		outFile      string
		space        string
		links        bool
		refreshNames bool
	)
	c := &cobra.Command{
		Use:   "message <messageId>",
		Short: "Read a single message and optionally download its attachments",
		Long: `Read a single message by ID, URL, or resource name.

Supported ID formats:
  - 3-segment ID: AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY
  - Chat web URL: https://chat.google.com/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY
  - Resource name: spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY
  - Short ID with --space: t-uT1uhCWAg.emH4eHFJkeY --space AAAA9GOspFY`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name, err := resolveStrictMessageName(args[0], space)
			if err != nil {
				return err
			}

			flags := &queryFlags{refreshNames: refreshNames}
			e, chatCl, err := engineWithClient(ctx, d, flags)
			if err != nil {
				return err
			}

			sm, err := e.Message(ctx, name)
			if err != nil {
				return gerr.Friendly(err)
			}
			if download && outFile != "" && len(sm.Message.Attachments) > 1 {
				return fmt.Errorf("cannot use --out when message has multiple attachments; use --output-dir instead")
			}
			sm.Opts = renderOpts(cmd, "", links)

			if err := writer(d).Render(sm); err != nil {
				return err
			}

			reportWarnings(cmd.ErrOrStderr(), sm.Warnings)

			if download {
				if len(sm.Message.Attachments) == 0 {
					fmt.Fprintln(cmd.ErrOrStderr(), "No attachments found in message.")
					return nil
				}

				dl := NewDownloader(NewChatMediaStrategy(chatCl))
				results, err := dl.DownloadAll(ctx, sm.Message.Attachments, outputDir, outFile)
				if err != nil {
					return err
				}

				outW := cmd.OutOrStdout()
				if d.OutputExplicit && d.OutputFormat != "text" {
					outW = cmd.ErrOrStderr()
				}
				for _, r := range results {
					label := strings.TrimSpace(sanitizeInline(r.Attachment.ContentName))
					if label == "" {
						label = sanitizeInline(filepath.Base(r.LocalPath))
					}
					if r.Err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: failed to download %s: %v\n", label, gerr.Friendly(r.Err))
					} else {
						fmt.Fprintf(outW, "Downloaded %s -> %s\n", label, sanitizeInline(r.LocalPath))
					}
				}
			}

			return nil
		},
	}

	c.Flags().BoolVar(&download, "download", false, "download all assets attached to this message")
	c.Flags().StringVar(&outputDir, "output-dir", ".", "directory to save downloaded assets")
	c.Flags().StringVar(&outFile, "out", "", "custom output filename for a single asset")
	c.Flags().StringVar(&space, "space", "", "space ID if passing a shortened message ID")
	addLinksFlag(c, &links)
	addRefreshNamesBoolFlag(c, &refreshNames)

	return c
}
