package chat

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/gerr"
	"github.com/bennv14/google_service_cli/internal/service"
)

func pinsCmd(d *service.Deps) *cobra.Command {
	var (
		group        string
		limit        int
		links        bool
		refreshNames bool
	)
	c := &cobra.Command{
		Use:   "pins <spaceId> [spaceId...]",
		Short: "List pinned messages in one or more Google Chat spaces",
		Long: `List and display full pinned messages for one or more explicit space IDs.

Each positional argument must be a space resource name ("spaces/<id>") or bare
space ID ("<id>"). Space display names and DM email addresses are not accepted;
use 'gsvc chat spaces' to look up space IDs.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return fmt.Errorf("invalid --limit %d: must be >= 0", limit)
			}
			switch group {
			case "", "space", "thread", "flat":
			default:
				return fmt.Errorf("invalid --group %q: use space, thread, or flat", group)
			}
			for _, raw := range args {
				if _, err := qualifySpaceID(raw); err != nil {
					return err
				}
			}

			ctx := cmd.Context()
			flags := &queryFlags{group: group, refreshNames: refreshNames}
			e, err := engine(ctx, d, flags)
			if err != nil {
				return err
			}
			res, err := e.Pins(ctx, PinsQuery{
				Spaces:           args,
				Limit:            limit,
				AccountIndex:     accountIndex(d),
				skipThreadTitles: !showsThreadTitles(d, flags),
			})
			if err != nil {
				return gerr.Friendly(err)
			}
			res.Opts = renderOpts(cmd, group, links)
			if err := writer(d).Render(res); err != nil {
				return err
			}
			report(cmd, res)
			return nil
		},
	}

	c.Flags().StringVar(&group, "group", "", "grouping: space | thread | flat (default: adapt to each space)")
	c.Flags().IntVar(&limit, "limit", 0, "maximum number of pinned messages in total (0 = no limit)")
	addLinksFlag(c, &links)
	addRefreshNamesBoolFlag(c, &refreshNames)
	return c
}

func pinCmd(d *service.Deps) *cobra.Command {
	var space string
	c := &cobra.Command{
		Use:   "pin <messageId|URL>",
		Short: "Pin a Google Chat message in its space",
		Long: `Pin an existing Google Chat message in its space.

Supported message reference formats:
  - 3-segment ID: AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY
  - Chat web URL: https://chat.google.com/room/AAAA9GOspFY/t-uT1uhCWAg/emH4eHFJkeY
  - Resource name: spaces/AAAA9GOspFY/messages/t-uT1uhCWAg.emH4eHFJkeY
  - Short ID with --space <spaceId>: t-uT1uhCWAg.emH4eHFJkeY --space AAAA9GOspFY`,
		Annotations: map[string]string{annotationNoDirectory: "true"},
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := resolveStrictMessageName(args[0], space); err != nil {
				return err
			}
			ctx := cmd.Context()
			w, err := newChatWriter(ctx, d, false, false)
			if err != nil {
				return err
			}
			res, err := w.Pin(ctx, args[0], space)
			if err != nil {
				return gerr.Friendly(err)
			}
			return writer(d).Render(res)
		},
	}

	c.Flags().StringVar(&space, "space", "", "space ID (spaces/<id> or bare <id>) if passing a shortened message ID")
	return c
}

func unpinCmd(d *service.Deps) *cobra.Command {
	var space string
	c := &cobra.Command{
		Use:   "unpin <messageId|URL|pinName>",
		Short: "Unpin a Google Chat message",
		Long: `Remove a pin from a Google Chat message.

Accepts every message reference format supported by 'gsvc chat pin', plus a pin
resource name ("spaces/<spaceId>/messagePins/<messageId>").`,
		Annotations: map[string]string{annotationNoDirectory: "true"},
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, _, err := resolveUnpinTarget(args[0], space); err != nil {
				return err
			}
			ctx := cmd.Context()
			w, err := newChatWriter(ctx, d, false, false)
			if err != nil {
				return err
			}
			res, err := w.Unpin(ctx, args[0], space)
			if err != nil {
				return gerr.Friendly(err)
			}
			return writer(d).Render(res)
		},
	}

	c.Flags().StringVar(&space, "space", "", "space ID (spaces/<id> or bare <id>) if passing a shortened message ID")
	return c
}
