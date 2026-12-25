// internal/service/docs/cmd_write.go
package docs

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bennv14/google_service_cli/internal/service"
)

func createCmd(d *service.Deps) *cobra.Command {
	var (
		filePath string
		plain    bool
	)
	c := &cobra.Command{
		Use:   "create <title> [text...]",
		Short: "Create a new Google Doc, optionally initialized from text, stdin, or a file",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			content, _, err := ReadTextInput(filePath, args[1:], cmd.InOrStdin(), true)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			meta, err := cl.Create(ctx, args[0], content, plain)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*meta)
		},
	}
	c.Flags().StringVarP(&filePath, "file", "f", "", "read initial content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	return c
}

func appendCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag  string
		filePath string
		plain    bool
	)
	c := &cobra.Command{
		Use:   "append <doc> [text...]",
		Short: "Append Markdown or plain text to the end of a tab",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			content, _, err := ReadTextInput(filePath, args[1:], cmd.InOrStdin(), false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.Append(ctx, ref.DocumentID, tabFlag, ref.TabID, content, plain)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVarP(&filePath, "file", "f", "", "read content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	return c
}

func insertCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag  string
		atFlag   string
		filePath string
		plain    bool
	)
	c := &cobra.Command{
		Use:   "insert <doc> [text...]",
		Short: "Insert Markdown or plain text at start, end, or a UTF-16 index",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if _, _, err := validateInsertAt(atFlag); err != nil {
				return err
			}
			content, _, err := ReadTextInput(filePath, args[1:], cmd.InOrStdin(), false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.Insert(ctx, ref.DocumentID, tabFlag, ref.TabID, atFlag, content, plain)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVar(&atFlag, "at", "start", "insertion position: start | end | <UTF-16 index>")
	c.Flags().StringVarP(&filePath, "file", "f", "", "read content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	return c
}

func replaceCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag   string
		matchCase bool
	)
	c := &cobra.Command{
		Use:   "replace <doc> <find> <replace>",
		Short: "Find and replace text across a Google Doc or within one tab",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if args[1] == "" {
				return errors.New("find text cannot be empty")
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.Replace(ctx, ref.DocumentID, tabFlag, ref.TabID, args[1], args[2], matchCase)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "restrict replacement to a specific tab ID or title")
	c.Flags().BoolVar(&matchCase, "match-case", false, "perform case-sensitive matching")
	return c
}

func updateCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag  string
		filePath string
		plain    bool
		revision string
		force    bool
	)
	c := &cobra.Command{
		Use:     "update <doc> [text...]",
		Aliases: []string{"write", "set"},
		Short:   "Replace the full body content of a tab from a file, stdin, or text",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			if revision != "" && force {
				return errors.New("cannot combine --revision and --force")
			}
			content, _, err := ReadTextInput(filePath, args[1:], cmd.InOrStdin(), false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.Update(ctx, ref.DocumentID, tabFlag, ref.TabID, content, plain, revision, force)
			if err != nil {
				if guardErr, ok := errors.AsType[*NonMarkdownGuardError](err); ok {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", guardErr.Error())
					return guardErr
				}
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVarP(&filePath, "file", "f", "", "read replacement content from a local UTF-8 file")
	c.Flags().BoolVar(&plain, "plain", false, "treat input as literal plain text instead of Markdown")
	c.Flags().StringVar(&revision, "revision", "", "require matching document revision ID before writing")
	c.Flags().BoolVar(&force, "force", false, "bypass non-Markdown element guard and skip revision conflict check")
	return c
}

func clearCmd(d *service.Deps) *cobra.Command {
	var (
		tabFlag  string
		revision string
	)
	c := &cobra.Command{
		Use:   "clear <doc>",
		Short: "Clear all body content of a tab while keeping the document and tabs intact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ParseDocRef(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			cl, err := client(ctx, d, ScopeDocuments)
			if err != nil {
				return err
			}
			res, err := cl.Clear(ctx, ref.DocumentID, tabFlag, ref.TabID, revision)
			if err != nil {
				return friendlyErr(err)
			}
			return d.Out.Render(*res)
		},
	}
	c.Flags().StringVar(&tabFlag, "tab", "", "target tab ID or title (default: URL ?tab= or first tab)")
	c.Flags().StringVar(&revision, "revision", "", "require matching document revision ID before clearing")
	return c
}
