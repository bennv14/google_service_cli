// internal/service/docs/cmd_read.go
package docs

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/service"
)

func infoCmd(d *service.Deps) *cobra.Command {
	return &cobra.Command{
		Use:     "info <doc>",
		Aliases: []string{"stat"},
		Short:   "Show metadata, revision ID, URL, and tabs for a Google Doc",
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
			info, err := cl.Info(ctx, ref.DocumentID)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*info)
		},
	}
}

func readCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag        string
		format         string
		sectionQuery   string
		sectionIndex   int
		includeHeading bool
	)
	c := &cobra.Command{
		Use:     "read <doc>",
		Aliases: []string{"get"},
		Short:   "Read a Google Doc tab or section as Markdown, plain text, or JSON",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			fmtNorm := strings.ToLower(strings.TrimSpace(format))
			if fmtNorm != "markdown" && fmtNorm != "text" {
				return fmt.Errorf("invalid --format %q: use markdown or text", format)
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
			cl, err := client(ctx, d, ScopeReadonly)
			if err != nil {
				return err
			}
			content, err := cl.Read(ctx, ref.DocumentID, tabFlag, ref.TabID, fmtNorm, sectionQuery, sectionIndex, includeHeading)
			if err != nil {
				return friendlyErr(err)
			}
			return writer(d, "text").Render(*content)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVar(&format, "format", "markdown", "rendering format for text output: markdown | text")
	c.Flags().StringVar(&sectionQuery, "section", "", `heading title or "Parent > Child" path to read`)
	c.Flags().IntVar(&sectionIndex, "index", 0, "1-based match index when --section matches multiple headings")
	c.Flags().BoolVar(&includeHeading, "include-heading", false, "include the heading line itself when --section is set")
	return c
}

func exportCmd(d *service.Deps) *cobra.Command {
	var (
		format  string
		outPath string
	)
	c := &cobra.Command{
		Use:   "export <doc>",
		Short: "Export a Google Doc to md, txt, pdf, docx, or html",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			resolvedFmt, err := resolveExportFormat(format, outPath)
			if err != nil {
				return err
			}
			isTTY := isTerminalWriter(cmd.OutOrStdout())
			if isBinaryExportFormat(resolvedFmt) && outPath == "" && isTTY {
				return fmt.Errorf("refusing to write binary %s output to a terminal: specify --out <file> or redirect stdout", resolvedFmt)
			}

			ctx := cmd.Context()
			exp, err := driveExporter(ctx, d)
			if err != nil {
				return err
			}
			var outW io.Writer
			if outPath == "" {
				outW = cmd.OutOrStdout()
			}
			if _, err := ExportDocument(ctx, exp, ref.DocumentID, resolvedFmt, outPath, outW, isTTY); err != nil {
				return friendlyDriveErr(err)
			}
			if outPath != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Exported to %s\n", CleanPath(outPath))
			}
			return nil
		},
	}
	c.Flags().StringVar(&format, "format", "", "export format: md | txt | pdf | docx | html (inferred from --out or default md)")
	c.Flags().StringVar(&outPath, "out", "", "local destination file path (default: stdout)")
	return c
}
