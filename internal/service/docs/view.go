// Package docs implements the Google Docs service commands, Markdown engine, and API client.
package docs

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/bennv14/google_service_cli/internal/output"
)

var (
	_ output.TableView = DocumentMeta{}
	_ output.TextView  = DocumentMeta{}
	_ output.TableView = DocumentInfo{}
	_ output.TextView  = DocumentInfo{}
	_ output.TableView = SectionList{}
	_ output.TextView  = SectionList{}
	_ output.TableView = DocumentContent{}
	_ output.TextView  = DocumentContent{}
	_ output.TableView = WriteResult{}
	_ output.TextView  = WriteResult{}
	_ output.TableView = ReplaceResult{}
	_ output.TextView  = ReplaceResult{}
)

func docURL(id string) string {
	return "https://docs.google.com/document/d/" + id + "/edit"
}

var tableCellReplacer = strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")

func sanitizeTableCell(s string) string {
	return tableCellReplacer.Replace(s)
}

// TabSummary describes a single Document Tab in a Google Doc.
type TabSummary struct {
	TabID        string `json:"tabId"`
	Title        string `json:"title"`
	Index        int64  `json:"index"`
	NestingLevel int64  `json:"nestingLevel"`
	ParentTabID  string `json:"parentTabId,omitempty"`
}

// DocumentMeta holds minimal metadata for a created document.
type DocumentMeta struct {
	DocumentID string `json:"documentId"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	RevisionID string `json:"revisionId,omitempty"`
}

func (m DocumentMeta) Headers() []string {
	return []string{"DOCUMENT_ID", "TITLE", "URL", "REVISION_ID"}
}

func (m DocumentMeta) Rows() [][]string {
	return [][]string{{
		m.DocumentID,
		sanitizeTableCell(m.Title),
		m.URL,
		m.RevisionID,
	}}
}

func (m DocumentMeta) Text(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "Title: %s (%s)\nURL: %s\n", m.Title, m.DocumentID, m.URL); err != nil {
		return err
	}
	if m.RevisionID != "" {
		if _, err := fmt.Fprintf(w, "Revision: %s\n", m.RevisionID); err != nil {
			return err
		}
	}
	return nil
}

// DocumentInfo represents full document metadata and tab hierarchy.
type DocumentInfo struct {
	DocumentID string       `json:"documentId"`
	Title      string       `json:"title"`
	URL        string       `json:"url"`
	RevisionID string       `json:"revisionId,omitempty"`
	Tabs       []TabSummary `json:"tabs"`
}

func (i DocumentInfo) Headers() []string {
	return []string{"TAB_ID", "TITLE", "LEVEL", "INDEX"}
}

func (i DocumentInfo) Rows() [][]string {
	rows := make([][]string, 0, len(i.Tabs))
	for _, tab := range i.Tabs {
		rows = append(rows, []string{
			tab.TabID,
			sanitizeTableCell(tab.Title),
			strconv.FormatInt(tab.NestingLevel, 10),
			strconv.FormatInt(tab.Index, 10),
		})
	}
	return rows
}

func (i DocumentInfo) Text(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "Title: %s (%s)\nURL: %s\n", i.Title, i.DocumentID, i.URL); err != nil {
		return err
	}
	if i.RevisionID != "" {
		if _, err := fmt.Fprintf(w, "Revision: %s\n", i.RevisionID); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "Tabs (%d):\n", len(i.Tabs)); err != nil {
		return err
	}
	for _, tab := range i.Tabs {
		indent := strings.Repeat("  ", max(0, int(tab.NestingLevel)))
		if _, err := fmt.Fprintf(w, "%s- %s (ID: %s, Index: %d)\n", indent, tab.Title, tab.TabID, tab.Index); err != nil {
			return err
		}
	}
	return nil
}

// SectionInfo describes a heading and its UTF-16 range within a tab body.
type SectionInfo struct {
	Index             int    `json:"index"`
	Level             int    `json:"level"`
	HeadingID         string `json:"headingId,omitempty"`
	Title             string `json:"title"`
	Path              string `json:"path"`
	HeadingStartIndex int64  `json:"headingStartIndex"`
	HeadingEndIndex   int64  `json:"headingEndIndex"`
	BodyStartIndex    int64  `json:"bodyStartIndex"`
	EndIndex          int64  `json:"endIndex"`
}

// SectionList renders the heading outline of a document tab.
type SectionList struct {
	DocumentID string        `json:"documentId"`
	TabID      string        `json:"tabId"`
	Sections   []SectionInfo `json:"sections"`
}

func (l SectionList) Headers() []string {
	return []string{"INDEX", "LEVEL", "TITLE", "PATH", "RANGE"}
}

func (l SectionList) Rows() [][]string {
	rows := make([][]string, 0, len(l.Sections))
	for _, s := range l.Sections {
		rows = append(rows, []string{
			strconv.Itoa(s.Index),
			fmt.Sprintf("H%d", s.Level),
			sanitizeTableCell(s.Title),
			sanitizeTableCell(s.Path),
			fmt.Sprintf("%d..%d", s.HeadingStartIndex, s.EndIndex),
		})
	}
	return rows
}

func (l SectionList) Text(w io.Writer) error {
	if len(l.Sections) == 0 {
		_, err := fmt.Fprintln(w, "(no headings)")
		return err
	}
	for _, s := range l.Sections {
		indent := strings.Repeat("  ", max(0, s.Level-1))
		if _, err := fmt.Fprintf(w, "%sH%d %s (%d..%d)\n", indent, s.Level, s.Title, s.HeadingStartIndex, s.EndIndex); err != nil {
			return err
		}
	}
	return nil
}

// DocumentContent holds rendered content and structure for a tab or section.
type DocumentContent struct {
	DocumentID       string        `json:"documentId"`
	Title            string        `json:"title"`
	RevisionID       string        `json:"revisionId,omitempty"`
	Tab              TabSummary    `json:"tab"`
	Section          *SectionInfo  `json:"section,omitempty"`
	Format           string        `json:"format"`
	Markdown         string        `json:"markdown"`
	PlainText        string        `json:"text"`
	Headings         []SectionInfo `json:"headings"`
	NonMarkdownCount int           `json:"nonMarkdownCount"`
}

func (c DocumentContent) Headers() []string {
	return []string{"DOCUMENT_ID", "TITLE", "TAB", "SECTION", "FORMAT", "HEADINGS", "NON_MARKDOWN"}
}

func (c DocumentContent) Rows() [][]string {
	sec := "-"
	if c.Section != nil {
		sec = sanitizeTableCell(c.Section.Path)
	}
	tabLabel := c.Tab.Title
	if tabLabel == "" {
		tabLabel = c.Tab.TabID
	}
	return [][]string{{
		c.DocumentID,
		sanitizeTableCell(c.Title),
		sanitizeTableCell(tabLabel),
		sec,
		c.Format,
		strconv.Itoa(len(c.Headings)),
		strconv.Itoa(c.NonMarkdownCount),
	}}
}

func (c DocumentContent) Text(w io.Writer) error {
	body := c.Markdown
	if strings.EqualFold(c.Format, "text") {
		body = c.PlainText
	}
	if body == "" {
		return nil
	}
	if _, err := io.WriteString(w, body); err != nil {
		return err
	}
	if !strings.HasSuffix(body, "\n") {
		_, err := io.WriteString(w, "\n")
		return err
	}
	return nil
}

// WriteResult captures the outcome of a write, section, clear, or edit operation.
type WriteResult struct {
	DocumentID     string `json:"documentId"`
	TabID          string `json:"tabId,omitempty"`
	Section        string `json:"section,omitempty"`
	Action         string `json:"action"`
	RevisionID     string `json:"revisionId,omitempty"`
	InsertedLength int64  `json:"insertedLength,omitempty"`
}

func (r WriteResult) Headers() []string {
	if r.Section != "" {
		return []string{"DOCUMENT_ID", "TAB_ID", "SECTION", "ACTION", "REVISION_ID", "INSERTED_LENGTH"}
	}
	return []string{"DOCUMENT_ID", "TAB_ID", "ACTION", "REVISION_ID", "INSERTED_LENGTH"}
}

func (r WriteResult) Rows() [][]string {
	if r.Section != "" {
		return [][]string{{
			r.DocumentID,
			r.TabID,
			sanitizeTableCell(r.Section),
			r.Action,
			r.RevisionID,
			strconv.FormatInt(r.InsertedLength, 10),
		}}
	}
	return [][]string{{
		r.DocumentID,
		r.TabID,
		r.Action,
		r.RevisionID,
		strconv.FormatInt(r.InsertedLength, 10),
	}}
}

func (r WriteResult) Text(w io.Writer) error {
	var parts []string
	if r.TabID != "" {
		parts = append(parts, "tab="+r.TabID)
	}
	if r.Section != "" {
		parts = append(parts, "section="+r.Section)
	}
	if r.RevisionID != "" {
		parts = append(parts, "revision="+r.RevisionID)
	}
	if r.InsertedLength > 0 {
		parts = append(parts, fmt.Sprintf("inserted=%d", r.InsertedLength))
	}
	if len(parts) > 0 {
		_, err := fmt.Fprintf(w, "%s %s (%s)\n", r.Action, r.DocumentID, strings.Join(parts, ", "))
		return err
	}
	_, err := fmt.Fprintf(w, "%s %s\n", r.Action, r.DocumentID)
	return err
}

// ReplaceResult captures the outcome of a find-and-replace operation.
type ReplaceResult struct {
	DocumentID         string `json:"documentId"`
	TabID              string `json:"tabId,omitempty"`
	Find               string `json:"find"`
	Replace            string `json:"replace"`
	OccurrencesChanged int64  `json:"occurrencesChanged"`
	RevisionID         string `json:"revisionId,omitempty"`
}

func (r ReplaceResult) Headers() []string {
	return []string{"DOCUMENT_ID", "TAB_ID", "OCCURRENCES_CHANGED", "REVISION_ID"}
}

func (r ReplaceResult) Rows() [][]string {
	tab := r.TabID
	if tab == "" {
		tab = "(all)"
	}
	return [][]string{{
		r.DocumentID,
		tab,
		strconv.FormatInt(r.OccurrencesChanged, 10),
		r.RevisionID,
	}}
}

func (r ReplaceResult) Text(w io.Writer) error {
	scope := "all tabs"
	if r.TabID != "" {
		scope = "tab " + r.TabID
	}
	_, err := fmt.Fprintf(w, "Replaced %d occurrence(s) in %s (%s)\n", r.OccurrencesChanged, r.DocumentID, scope)
	return err
}
