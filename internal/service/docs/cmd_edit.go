// internal/service/docs/cmd_edit.go
package docs

import (
	"errors"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/service"
)

func editCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag        string
		sectionQuery   string
		sectionIndex   int
		includeHeading bool
		force          bool
		dryRun         bool
	)
	c := &cobra.Command{
		Use:   "edit <doc>",
		Short: "Edit a Google Doc tab or section interactively in $VISUAL / $EDITOR",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("section") && strings.TrimSpace(sectionQuery) == "" {
				return errors.New("section heading cannot be empty")
			}
			trimmedSection := strings.TrimSpace(sectionQuery)
			if trimmedSection == "" && includeHeading {
				return errors.New("--include-heading requires --section")
			}
			if sectionIndex < 0 || (cmd.Flags().Changed("index") && sectionIndex < 1) {
				return errors.New("--index must be >= 1")
			}
			if trimmedSection == "" && (sectionIndex > 0 || cmd.Flags().Changed("index")) {
				return errors.New("--index requires --section")
			}

			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			runner := testEditorRunner
			if runner == nil {
				runner = NewExecEditorRunner(cmd.InOrStdin(), cmd.ErrOrStderr(), cmd.ErrOrStderr())
			}
			res, err := RunEdit(ctx, cl, EditOpts{
				DocID:          ref.DocumentID,
				TabFlag:        tabFlag,
				URLTabID:       ref.TabID,
				SectionQuery:   sectionQuery,
				SectionIndex:   sectionIndex,
				IncludeHeading: includeHeading,
				Force:          force,
				DryRun:         dryRun,
				Runner:         runner,
				Getenv:         os.Getenv,
				Stderr:         cmd.ErrOrStderr(),
			})
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVar(&sectionQuery, "section", "", `edit only a single heading section (title or "Parent > Child")`)
	c.Flags().IntVar(&sectionIndex, "index", 0, "1-based match index when --section matches multiple headings")
	c.Flags().BoolVar(&includeHeading, "include-heading", false, "include the heading line itself when --section is set")
	c.Flags().BoolVar(&force, "force", false, "bypass non-Markdown guard and skip revision conflict check")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print a unified diff to stderr instead of pushing changes")
	return c
}
