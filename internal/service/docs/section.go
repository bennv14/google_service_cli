package docs

import (
	"errors"
	"fmt"
	"strings"

	docsapi "google.golang.org/api/docs/v1"
)

// IndexRange represents a half-open UTF-16 range [Start, End) in a tab body.
type IndexRange struct {
	Start int64
	End   int64
}

func headingLevel(style *docsapi.ParagraphStyle) int {
	if style == nil {
		return 0
	}
	switch style.NamedStyleType {
	case "HEADING_1":
		return 1
	case "HEADING_2":
		return 2
	case "HEADING_3":
		return 3
	case "HEADING_4":
		return 4
	case "HEADING_5":
		return 5
	case "HEADING_6":
		return 6
	default:
		return 0
	}
}

func paragraphPlainTitle(p *docsapi.Paragraph) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	for _, pe := range p.Elements {
		if pe.TextRun != nil {
			b.WriteString(pe.TextRun.Content)
		}
	}
	return strings.TrimSpace(strings.ReplaceAll(b.String(), "\v", " "))
}

// ExtractSections scans body.Content for HEADING_1..HEADING_6 paragraphs and computes
// hierarchical paths and UTF-16 section boundaries.
func ExtractSections(body *docsapi.Body) []SectionInfo {
	if body == nil || len(body.Content) == 0 {
		return []SectionInfo{}
	}

	bodyLimit := max(int64(1), bodyEndIndex(body)-1)

	type stackEntry struct {
		level int
		title string
	}
	var stack []stackEntry
	sections := []SectionInfo{}

	for _, elem := range body.Content {
		if elem.Paragraph == nil {
			continue
		}
		lvl := headingLevel(elem.Paragraph.ParagraphStyle)
		if lvl == 0 {
			continue
		}
		title := paragraphPlainTitle(elem.Paragraph)
		for len(stack) > 0 && stack[len(stack)-1].level >= lvl {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, stackEntry{level: lvl, title: title})

		pathParts := make([]string, len(stack))
		for i, e := range stack {
			pathParts[i] = e.title
		}
		headingID := ""
		if elem.Paragraph.ParagraphStyle != nil {
			headingID = elem.Paragraph.ParagraphStyle.HeadingId
		}
		bodyStart := min(elem.EndIndex, bodyLimit)
		sections = append(sections, SectionInfo{
			Index:             len(sections) + 1,
			Level:             lvl,
			HeadingID:         headingID,
			Title:             title,
			Path:              strings.Join(pathParts, " > "),
			HeadingStartIndex: elem.StartIndex,
			HeadingEndIndex:   elem.EndIndex,
			BodyStartIndex:    bodyStart,
			EndIndex:          bodyLimit,
		})
	}

	for i := range sections {
		for j := i + 1; j < len(sections); j++ {
			if sections[j].Level <= sections[i].Level {
				sections[i].EndIndex = max(sections[i].BodyStartIndex, min(sections[j].HeadingStartIndex, bodyLimit))
				break
			}
		}
	}

	return sections
}

func normalizeSectionPath(q string) string {
	parts := strings.Split(q, ">")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, " > ")
}

// ResolveSection resolves a heading title or "Parent > Child" path, using 1-based index
// to disambiguate duplicate headings when index > 0.
func ResolveSection(sections []SectionInfo, query string, index int) (SectionInfo, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return SectionInfo{}, errors.New("section heading cannot be empty")
	}
	if index < 0 {
		return SectionInfo{}, errors.New("--index must be >= 1")
	}

	var matches []SectionInfo
	if strings.Contains(q, ">") {
		norm := normalizeSectionPath(q)
		for _, s := range sections {
			if strings.EqualFold(s.Path, norm) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 0 {
			for _, s := range sections {
				if strings.EqualFold(s.Title, q) {
					matches = append(matches, s)
				}
			}
		}
	} else {
		for _, s := range sections {
			if strings.EqualFold(s.Title, q) {
				matches = append(matches, s)
			}
		}
	}

	if len(matches) == 0 {
		if len(sections) == 0 {
			return SectionInfo{}, fmt.Errorf("section %q not found (document has no headings)", q)
		}
		var avail []string
		for _, s := range sections {
			avail = append(avail, fmt.Sprintf("H%d %q", s.Level, s.Path))
		}
		return SectionInfo{}, fmt.Errorf("section %q not found; available headings: %s", q, strings.Join(avail, ", "))
	}

	if len(matches) == 1 {
		if index > 1 {
			return SectionInfo{}, fmt.Errorf("--index %d out of range: only 1 section matched %q", index, q)
		}
		return matches[0], nil
	}

	if index > 0 {
		if index > len(matches) {
			return SectionInfo{}, fmt.Errorf("--index %d out of range: %d sections matched %q", index, len(matches), q)
		}
		return matches[index-1], nil
	}

	var choices []string
	for i, m := range matches {
		choices = append(choices, fmt.Sprintf("%d: %q (%d..%d)", i+1, m.Path, m.HeadingStartIndex, m.EndIndex))
	}
	return SectionInfo{}, fmt.Errorf("ambiguous section %q matches %d headings: %s; specify --index <n> or full path", q, len(matches), strings.Join(choices, "; "))
}

func sectionRange(sec SectionInfo, includeHeading bool) IndexRange {
	if includeHeading {
		return IndexRange{Start: sec.HeadingStartIndex, End: sec.EndIndex}
	}
	return IndexRange{Start: sec.BodyStartIndex, End: sec.EndIndex}
}

// sectionReachesTabEnd reports whether sec extends to the end of the tab body
// (i.e., no subsequent heading has level <= sec.Level).
func sectionReachesTabEnd(sections []SectionInfo, sec SectionInfo) bool {
	idx := sec.Index - 1
	if idx < 0 || idx >= len(sections) {
		return false
	}
	for j := idx + 1; j < len(sections); j++ {
		if sections[j].Level <= sec.Level {
			return false
		}
	}
	return true
}

// sectionReadRange returns the unclamped UTF-16 range used for reading and
// non-Markdown scanning so trailing 1-code-unit paragraphs at [bodyLimit, bodyEnd)
// (such as horizontal rules or anchored positioned objects) are included without
// leaking subsequent headings or the heading itself when includeHeading is false.
func sectionReadRange(sections []SectionInfo, sec SectionInfo, bodyEnd int64, includeHeading bool) IndexRange {
	start := sec.HeadingEndIndex
	if includeHeading {
		start = sec.HeadingStartIndex
	}
	end := sec.EndIndex
	if sectionReachesTabEnd(sections, sec) {
		end = bodyEnd
	}
	return IndexRange{Start: start, End: end}
}
