// internal/service/docs/cmd_section.go
package docs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/service"
)

func sectionCmd(d *service.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "section",
		Aliases: []string{"sec"},
		Short:   "Inspect and edit individual heading sections of a Google Doc",
	}
	cmd.AddCommand(
		sectionListCmd(d),
		sectionReadCmd(d),
		sectionReplaceCmd(d),
		sectionAppendCmd(d),
	)
	return cmd
}

func sectionListCmd(d *service.Deps) *cobra.Command {
	var tabFlag string
	c := &cobra.Command{
		Use:     "list <doc>",
		Aliases: []string{"ls"},
		Short:   "List heading sections and UTF-16 ranges in a tab",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeReadonly)
			if err != nil {
				return err
			}
			list, err := cl.ListSections(ctx, ref.DocumentID, tabFlag, ref.TabID)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*list)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	return c
}

func sectionReadCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag        string
		format         string
		sectionIndex   int
		includeHeading bool
	)
	c := &cobra.Command{
		Use:     "read <doc> <heading>",
		Aliases: []string{"get"},
		Short:   "Read a single heading section as Markdown, plain text, or JSON",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(args[1]) == "" {
				return errors.New("section heading cannot be empty")
			}
			fmtNorm := strings.ToLower(strings.TrimSpace(format))
			if fmtNorm != "markdown" && fmtNorm != "text" {
				return fmt.Errorf("invalid --format %q: use markdown or text", format)
			}
			if sectionIndex < 0 || (cmd.Flags().Changed("index") && sectionIndex < 1) {
				return errors.New("--index must be >= 1")
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeReadonly)
			if err != nil {
				return err
			}
			content, err := cl.Read(ctx, ref.DocumentID, tabFlag, ref.TabID, fmtNorm, args[1], sectionIndex, includeHeading)
			if err != nil {
				return friendlyErr(err)
			}
			return writer(d, "text").Render(*content)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVar(&format, "format", "markdown", "rendering format for text output: markdown | text")
	c.Flags().IntVar(&sectionIndex, "index", 0, "1-based match index when multiple headings share the same title")
	c.Flags().BoolVar(&includeHeading, "include-heading", false, "include the heading line itself")
	return c
}

func sectionReplaceCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag        string
		sectionIndex   int
		includeHeading bool
		filePath       string
		plain          bool
		force          bool
	)
	c := &cobra.Command{
		Use:   "replace <doc> <heading> [text...]",
		Short: "Replace a single heading section without disturbing the rest of the document",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(args[1]) == "" {
				return errors.New("section heading cannot be empty")
			}
			if sectionIndex < 0 || (cmd.Flags().Changed("index") && sectionIndex < 1) {
				return errors.New("--index must be >= 1")
			}
			content, _, err := ReadTextInput(filePath, args[2:], cmd.InOrStdin(), false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.ReplaceSection(ctx, ref.DocumentID, tabFlag, ref.TabID, args[1], sectionIndex, includeHeading, content, plain, "", force)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().IntVar(&sectionIndex, "index", 0, "1-based match index when multiple headings share the same title")
	c.Flags().BoolVar(&includeHeading, "include-heading", false, "replace the heading line itself along with its body")
	c.Flags().StringVarP(&filePath, "file", "f", "", "read replacement content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	c.Flags().BoolVar(&force, "force", false, "bypass non-Markdown element guard and skip revision conflict check")
	return c
}

func sectionAppendCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag      string
		sectionIndex int
		filePath     string
		plain        bool
	)
	c := &cobra.Command{
		Use:   "append <doc> <heading> [text...]",
		Short: "Append Markdown or plain text to the end of a single heading section",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(args[1]) == "" {
				return errors.New("section heading cannot be empty")
			}
			if sectionIndex < 0 || (cmd.Flags().Changed("index") && sectionIndex < 1) {
				return errors.New("--index must be >= 1")
			}
			content, _, err := ReadTextInput(filePath, args[2:], cmd.InOrStdin(), false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.AppendSection(ctx, ref.DocumentID, tabFlag, ref.TabID, args[1], sectionIndex, content, plain)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().IntVar(&sectionIndex, "index", 0, "1-based match index when multiple headings share the same title")
	c.Flags().StringVarP(&filePath, "file", "f", "", "read content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	return c
}
