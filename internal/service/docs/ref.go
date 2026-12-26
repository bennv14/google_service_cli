package docs

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	docsapi "google.golang.org/api/docs/v1"
)

// DocRef identifies a Google Doc and an optional tab parsed from a URL.
type DocRef struct {
	DocumentID string
	TabID      string
}

// ParseDocRef parses a Google Docs web URL or raw document ID.
func ParseDocRef(raw string) (DocRef, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DocRef{}, errors.New("document ID or URL cannot be empty")
	}

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return DocRef{}, fmt.Errorf("invalid document URL %q: %w", raw, err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return DocRef{}, fmt.Errorf("unsupported URL scheme %q: expected http or https", u.Scheme)
		}
		if !strings.EqualFold(u.Hostname(), "docs.google.com") {
			return DocRef{}, fmt.Errorf("unsupported host %q: expected a docs.google.com document URL", u.Hostname())
		}
		id, ok := extractDocIDFromPath(u.Path)
		if !ok {
			return DocRef{}, fmt.Errorf("could not extract document ID from URL %q: expected /document/d/<id>", raw)
		}
		if err := validateDocID(id); err != nil {
			return DocRef{}, fmt.Errorf("invalid document ID in URL %q: %w", raw, err)
		}
		return DocRef{
			DocumentID: id,
			TabID:      strings.TrimSpace(u.Query().Get("tab")),
		}, nil
	}

	if err := validateDocID(s); err != nil {
		return DocRef{}, err
	}
	return DocRef{DocumentID: s}, nil
}

func extractDocIDFromPath(p string) (string, bool) {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return "", false
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) < 3 || segs[0] != "document" {
		return "", false
	}
	// /document/d/<id>[/...]
	if segs[1] == "d" && segs[2] != "" {
		return segs[2], true
	}
	// /document/u/<n>/d/<id>[/...]
	if len(segs) >= 5 && segs[1] == "u" && segs[3] == "d" && segs[4] != "" {
		return segs[4], true
	}
	return "", false
}

func validateDocID(id string) error {
	if id == "" {
		return errors.New("document ID cannot be empty")
	}
	if id == "." || id == ".." {
		return fmt.Errorf("invalid document ID %q: dot path segments are not allowed", id)
	}
	for _, r := range id {
		if unicode.IsSpace(r) || r < 0x20 || r == 0x7f || strings.ContainsRune(`/@?#:\%`, r) {
			return fmt.Errorf("invalid document ID %q: contains forbidden character %q", id, r)
		}
	}
	return nil
}

// ResolvedTab holds flattened metadata and content pointers for a Google Docs tab.
type ResolvedTab struct {
	TabID             string
	Title             string
	Index             int64
	NestingLevel      int64
	ParentTabID       string
	Tab               *docsapi.Tab
	Body              *docsapi.Body
	Lists             map[string]docsapi.List
	InlineObjects     map[string]docsapi.InlineObject
	PositionedObjects map[string]docsapi.PositionedObject
}

// Summary converts this resolved tab into its output TabSummary representation.
func (t *ResolvedTab) Summary() TabSummary {
	return TabSummary{
		TabID:        t.TabID,
		Title:        t.Title,
		Index:        t.Index,
		NestingLevel: t.NestingLevel,
		ParentTabID:  t.ParentTabID,
	}
}

// BodyEndIndex returns the exclusive UTF-16 end index of the tab body (minimum 2).
func (t *ResolvedTab) BodyEndIndex() int64 {
	return bodyEndIndex(t.Body)
}

func bodyEndIndex(body *docsapi.Body) int64 {
	if body == nil || len(body.Content) == 0 {
		return 2
	}
	end := body.Content[len(body.Content)-1].EndIndex
	if end < 2 {
		return 2
	}
	return end
}

// needsLeadingNewline reports whether the final paragraph before the immutable
// trailing newline contains text, non-newline elements, or a visible bottom
// border (horizontal rule).
func needsLeadingNewline(body *docsapi.Body) bool {
	if body == nil || len(body.Content) == 0 {
		return false
	}
	last := body.Content[len(body.Content)-1]
	if last.Paragraph == nil {
		return false
	}
	return last.EndIndex-last.StartIndex > 1 || hasVisibleBorderBottom(last.Paragraph.ParagraphStyle)
}

// FlattenTabs recursively flattens doc.Tabs in pre-order traversal.
// If doc.Tabs is empty (e.g. a legacy single-body response), it synthesizes
// a single default tab wrapping doc.Body.
func FlattenTabs(doc *docsapi.Document) []*ResolvedTab {
	if doc == nil {
		return nil
	}
	if len(doc.Tabs) == 0 {
		title := doc.Title
		if title == "" {
			title = "Document"
		}
		return []*ResolvedTab{{
			Title:             title,
			Body:              doc.Body,
			Lists:             doc.Lists,
			InlineObjects:     doc.InlineObjects,
			PositionedObjects: doc.PositionedObjects,
		}}
	}
	var out []*ResolvedTab
	var walk func(tabs []*docsapi.Tab, parentID string, depth int64)
	walk = func(tabs []*docsapi.Tab, parentID string, depth int64) {
		for _, tab := range tabs {
			if tab == nil {
				continue
			}
			rt := &ResolvedTab{
				NestingLevel: depth,
				ParentTabID:  parentID,
				Tab:          tab,
			}
			if tab.TabProperties != nil {
				rt.TabID = tab.TabProperties.TabId
				rt.Title = tab.TabProperties.Title
				rt.Index = tab.TabProperties.Index
				if tab.TabProperties.NestingLevel > 0 {
					rt.NestingLevel = tab.TabProperties.NestingLevel
				}
				if tab.TabProperties.ParentTabId != "" {
					rt.ParentTabID = tab.TabProperties.ParentTabId
				}
			}
			if tab.DocumentTab != nil {
				rt.Body = tab.DocumentTab.Body
				rt.Lists = tab.DocumentTab.Lists
				rt.InlineObjects = tab.DocumentTab.InlineObjects
				rt.PositionedObjects = tab.DocumentTab.PositionedObjects
			}
			out = append(out, rt)
			if len(tab.ChildTabs) > 0 {
				walk(tab.ChildTabs, rt.TabID, rt.NestingLevel+1)
			}
		}
	}
	walk(doc.Tabs, "", 0)
	return out
}

// ResolveTab selects the target tab using tabFlag (highest priority), then urlTabID,
// then defaulting to the first tab.
func ResolveTab(doc *docsapi.Document, tabFlag, urlTabID string) (*ResolvedTab, error) {
	tabs := FlattenTabs(doc)
	if len(tabs) == 0 {
		return nil, errors.New("document has no tabs")
	}

	selector := strings.TrimSpace(tabFlag)
	if selector == "" {
		selector = strings.TrimSpace(urlTabID)
	}
	if selector == "" {
		return tabs[0], nil
	}

	for _, tab := range tabs {
		if tab.TabID != "" && tab.TabID == selector {
			return tab, nil
		}
	}

	var matches []*ResolvedTab
	for _, tab := range tabs {
		if strings.EqualFold(tab.Title, selector) {
			matches = append(matches, tab)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		var desc []string
		for _, m := range matches {
			desc = append(desc, fmt.Sprintf("%s (%q)", m.TabID, m.Title))
		}
		return nil, fmt.Errorf("ambiguous tab %q matches multiple tabs: %s; specify --tab <tabId>", selector, strings.Join(desc, ", "))
	}

	var avail []string
	for _, tab := range tabs {
		avail = append(avail, fmt.Sprintf("%s (%q)", tab.TabID, tab.Title))
	}
	return nil, fmt.Errorf("tab %q not found; available tabs: %s", selector, strings.Join(avail, ", "))
}
