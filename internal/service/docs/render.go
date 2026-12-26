package docs

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	docsapi "google.golang.org/api/docs/v1"
)

// NonMarkdownReport counts rich Docs elements that cannot be represented losslessly in Markdown.
type NonMarkdownReport struct {
	Total  int
	Counts map[string]int
}

func (r *NonMarkdownReport) add(kind string, n int) {
	if n <= 0 {
		return
	}
	if r.Counts == nil {
		r.Counts = make(map[string]int)
	}
	r.Counts[kind] += n
	r.Total += n
}

// Summary formats a deterministic human-readable summary of counted elements.
func (r NonMarkdownReport) Summary() string {
	if r.Total == 0 || len(r.Counts) == 0 {
		return ""
	}
	keys := make([]string, 0, len(r.Counts))
	for k := range r.Counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", r.Counts[k], k))
	}
	return strings.Join(parts, ", ")
}

// RenderResult holds Markdown, plain text, and non-Markdown element counts.
type RenderResult struct {
	Markdown    string
	Text        string
	NonMarkdown NonMarkdownReport
}

// RenderTab renders an entire ResolvedTab body to Markdown and plain text.
func RenderTab(tab *ResolvedTab) RenderResult {
	return RenderRange(tab, nil)
}

// RenderRange renders elements within bounds (or full tab if bounds is nil).
func RenderRange(tab *ResolvedTab, bounds *IndexRange) RenderResult {
	if tab == nil || tab.Body == nil || len(tab.Body.Content) == 0 {
		return RenderResult{}
	}
	if bounds != nil && bounds.Start >= bounds.End {
		return RenderResult{}
	}

	type block struct {
		md     string
		txt    string
		isList bool
		listID string
	}

	var (
		blocks            []block
		report            NonMarkdownReport
		codeLines         []string
		pendingBlankLines int
	)

	flushCodeBlock := func() {
		if len(codeLines) == 0 {
			pendingBlankLines = 0
			return
		}
		blocks = append(blocks, block{
			md:  wrapFencedCodeBlock(codeLines),
			txt: strings.Join(codeLines, "\n"),
		})
		codeLines = nil
		pendingBlankLines = 0
	}

	for _, elem := range tab.Body.Content {
		if bounds != nil {
			if elem.StartIndex < bounds.Start || elem.StartIndex >= bounds.End {
				continue
			}
		}

		switch {
		case elem.TableOfContents != nil:
			flushCodeBlock()
			report.add("table of contents", 1)
			blocks = append(blocks, block{md: "[table of contents]", txt: "[table of contents]"})

		case elem.Table != nil:
			flushCodeBlock()
			mdTbl, txtTbl := renderTable(elem.Table, tab.Lists, &report)
			if mdTbl != "" || txtTbl != "" {
				blocks = append(blocks, block{md: mdTbl, txt: txtTbl})
			}

		case elem.Paragraph != nil:
			if codeLine, isCode, isBlankIndented := classifyCodeBlockParagraph(elem.Paragraph); isCode {
				if len(codeLines) > 0 && pendingBlankLines > 0 {
					for range pendingBlankLines {
						codeLines = append(codeLines, "")
					}
				}
				pendingBlankLines = 0
				codeLines = append(codeLines, codeLine)
				continue
			} else if isBlankIndented && len(codeLines) > 0 {
				pendingBlankLines++
				continue
			}
			flushCodeBlock()
			mdLine, txtLine, isList, listID, ok := renderParagraph(elem.Paragraph, tab.Lists, &report)
			if !ok {
				continue
			}
			blocks = append(blocks, block{md: mdLine, txt: txtLine, isList: isList, listID: listID})
		}
	}
	flushCodeBlock()

	var mdOut, txtOut strings.Builder
	for i, b := range blocks {
		if i > 0 {
			prev := blocks[i-1]
			if prev.isList && b.isList && prev.listID == b.listID {
				mdOut.WriteByte('\n')
				txtOut.WriteByte('\n')
			} else {
				mdOut.WriteString("\n\n")
				txtOut.WriteString("\n\n")
			}
		}
		mdOut.WriteString(b.md)
		txtOut.WriteString(b.txt)
	}

	return RenderResult{
		Markdown:    mdOut.String(),
		Text:        txtOut.String(),
		NonMarkdown: report,
	}
}

func renderParagraph(p *docsapi.Paragraph, lists map[string]docsapi.List, report *NonMarkdownReport) (md, txt string, isList bool, listID string, ok bool) {
	if len(p.PositionedObjectIds) > 0 {
		report.add("positioned object", len(p.PositionedObjectIds))
	}

	var (
		mdBuf      strings.Builder
		txtBuf     strings.Builder
		hasHR      bool
		hasContent bool
	)

	for _, pe := range p.Elements {
		switch {
		case pe.HorizontalRule != nil:
			hasHR = true
		case pe.InlineObjectElement != nil:
			report.add("inline image/object", 1)
			id := pe.InlineObjectElement.InlineObjectId
			mdBuf.WriteString(fmt.Sprintf("![image](inline-object:%s)", id))
			txtBuf.WriteString("[image]")
			hasContent = true
		case pe.FootnoteReference != nil:
			report.add("footnote", 1)
			mdBuf.WriteString("[footnote]")
			txtBuf.WriteString("[footnote]")
			hasContent = true
		case pe.Equation != nil:
			report.add("equation", 1)
			mdBuf.WriteString("[equation]")
			txtBuf.WriteString("[equation]")
			hasContent = true
		case pe.Person != nil:
			report.add("person chip", 1)
			label := "[person]"
			if pe.Person.PersonProperties != nil {
				if pe.Person.PersonProperties.Name != "" {
					label = "@" + pe.Person.PersonProperties.Name
				} else if pe.Person.PersonProperties.Email != "" {
					label = "@" + pe.Person.PersonProperties.Email
				}
			}
			mdBuf.WriteString(label)
			txtBuf.WriteString(label)
			hasContent = true
		case pe.RichLink != nil:
			report.add("rich link", 1)
			if pe.RichLink.RichLinkProperties != nil && pe.RichLink.RichLinkProperties.Uri != "" {
				title := pe.RichLink.RichLinkProperties.Title
				if title == "" {
					title = pe.RichLink.RichLinkProperties.Uri
				}
				mdBuf.WriteString(fmt.Sprintf("[%s](%s)", title, pe.RichLink.RichLinkProperties.Uri))
				txtBuf.WriteString(title)
			} else {
				mdBuf.WriteString("[rich link]")
				txtBuf.WriteString("[rich link]")
			}
			hasContent = true
		case pe.AutoText != nil:
			report.add("auto text", 1)
			mdBuf.WriteString("[auto-text]")
			txtBuf.WriteString("[auto-text]")
			hasContent = true
		case pe.TextRun != nil:
			raw := strings.TrimSuffix(pe.TextRun.Content, "\n")
			if raw == "" {
				continue
			}
			rawMD := strings.ReplaceAll(raw, "\v", "  \n")
			rawTxt := strings.ReplaceAll(raw, "\v", "\n")
			mdBuf.WriteString(formatTextRunMarkdown(rawMD, pe.TextRun.TextStyle))
			txtBuf.WriteString(rawTxt)
			if strings.TrimSpace(raw) != "" {
				hasContent = true
			}
		}
	}

	if hasHR || (!hasContent && hasVisibleBorderBottom(p.ParagraphStyle)) {
		return "---", "---", false, "", true
	}

	mdStr := mdBuf.String()
	txtStr := txtBuf.String()
	if !hasContent && strings.TrimSpace(txtStr) == "" {
		return "", "", false, "", false
	}

	if p.Bullet != nil {
		indent := strings.Repeat("  ", max(0, int(p.Bullet.NestingLevel)))
		marker := "- "
		if isOrderedList(lists, p.Bullet.ListId, p.Bullet.NestingLevel) {
			marker = "1. "
		}
		return indent + marker + mdStr, indent + marker + txtStr, true, p.Bullet.ListId, true
	}

	if p.ParagraphStyle != nil {
		if lvl := headingLevel(p.ParagraphStyle); lvl > 0 {
			return strings.Repeat("#", lvl) + " " + strings.TrimSpace(mdStr), strings.TrimSpace(txtStr), false, "", true
		}
		if p.ParagraphStyle.NamedStyleType == "TITLE" {
			return "# " + strings.TrimSpace(mdStr), strings.TrimSpace(txtStr), false, "", true
		}
		if hasVisibleBorderLeft(p.ParagraphStyle) {
			return "> " + strings.ReplaceAll(mdStr, "\n", "\n> "), txtStr, false, "", true
		}
	}

	return mdStr, txtStr, false, "", true
}

func renderTable(tbl *docsapi.Table, lists map[string]docsapi.List, report *NonMarkdownReport) (string, string) {
	if tbl == nil || len(tbl.TableRows) == 0 {
		return "", ""
	}
	var mdRows [][]string
	var txtRows [][]string
	maxCols := 0

	for _, row := range tbl.TableRows {
		var mRow, tRow []string
		for _, cell := range row.TableCells {
			var cellMD, cellTxt []string
			for _, ce := range cell.Content {
				if ce.Paragraph != nil {
					m, t, _, _, ok := renderParagraph(ce.Paragraph, lists, report)
					if ok {
						cellMD = append(cellMD, m)
						cellTxt = append(cellTxt, t)
					}
				} else if ce.Table != nil {
					report.add("nested table", 1)
					cellMD = append(cellMD, "[nested table]")
					cellTxt = append(cellTxt, "[nested table]")
				} else if ce.TableOfContents != nil {
					report.add("table of contents", 1)
				}
			}
			mdJoined := strings.ReplaceAll(strings.Join(cellMD, "<br>"), "\n", "<br>")
			mdJoined = strings.ReplaceAll(mdJoined, "|", `\|`)
			txtJoined := strings.Join(cellTxt, " ")
			mRow = append(mRow, mdJoined)
			tRow = append(tRow, txtJoined)
		}
		if len(mRow) > maxCols {
			maxCols = len(mRow)
		}
		mdRows = append(mdRows, mRow)
		txtRows = append(txtRows, tRow)
	}
	if maxCols == 0 {
		return "", ""
	}

	var mdB, txtB strings.Builder
	for rIdx, row := range mdRows {
		for len(row) < maxCols {
			row = append(row, "")
		}
		mdB.WriteString("| ")
		mdB.WriteString(strings.Join(row, " | "))
		mdB.WriteString(" |")
		if rIdx == 0 {
			sep := make([]string, maxCols)
			for i := range sep {
				sep[i] = "---"
			}
			mdB.WriteString("\n| ")
			mdB.WriteString(strings.Join(sep, " | "))
			mdB.WriteString(" |")
		}
		if rIdx < len(mdRows)-1 {
			mdB.WriteByte('\n')
		}
	}

	for rIdx, row := range txtRows {
		txtB.WriteString(strings.Join(row, "\t"))
		if rIdx < len(txtRows)-1 {
			txtB.WriteByte('\n')
		}
	}
	return mdB.String(), txtB.String()
}

func isOrderedList(lists map[string]docsapi.List, listID string, nestingLevel int64) bool {
	if lists == nil || listID == "" {
		return false
	}
	lst, ok := lists[listID]
	if !ok || lst.ListProperties == nil {
		return false
	}
	idx := int(nestingLevel)
	if idx < 0 || idx >= len(lst.ListProperties.NestingLevels) {
		return false
	}
	nl := lst.ListProperties.NestingLevels[idx]
	if nl == nil {
		return false
	}
	switch nl.GlyphType {
	case "DECIMAL", "ALPHA", "UPPER_ALPHA", "ROMAN", "UPPER_ROMAN":
		return true
	default:
		return false
	}
}

func hasVisibleBorderBottom(style *docsapi.ParagraphStyle) bool {
	return style != nil && style.BorderBottom != nil && style.BorderBottom.Width != nil && style.BorderBottom.Width.Magnitude > 0
}

func hasVisibleBorderLeft(style *docsapi.ParagraphStyle) bool {
	return style != nil && style.BorderLeft != nil && style.BorderLeft.Width != nil && style.BorderLeft.Width.Magnitude > 0
}

func hasIndentStart(style *docsapi.ParagraphStyle) bool {
	return style != nil && style.IndentStart != nil && style.IndentStart.Magnitude > 0
}

func classifyCodeBlockParagraph(p *docsapi.Paragraph) (line string, isCode bool, isBlankIndented bool) {
	if p == nil || p.Bullet != nil || len(p.PositionedObjectIds) > 0 {
		return "", false, false
	}
	if !hasIndentStart(p.ParagraphStyle) ||
		headingLevel(p.ParagraphStyle) > 0 ||
		p.ParagraphStyle.NamedStyleType == "TITLE" ||
		hasVisibleBorderLeft(p.ParagraphStyle) ||
		hasVisibleBorderBottom(p.ParagraphStyle) {
		return "", false, false
	}

	var buf strings.Builder
	hasText := false
	for _, pe := range p.Elements {
		if pe.TextRun == nil {
			return "", false, false
		}
		raw := strings.TrimSuffix(pe.TextRun.Content, "\n")
		if raw == "" {
			continue
		}
		ts := pe.TextRun.TextStyle
		if ts == nil || ts.WeightedFontFamily == nil || !isMonospaceFont(ts.WeightedFontFamily.FontFamily) {
			return "", false, false
		}
		if ts.Link != nil && ts.Link.Url != "" {
			return "", false, false
		}
		buf.WriteString(strings.ReplaceAll(raw, "\v", "\n"))
		hasText = true
	}
	if !hasText {
		return "", false, true
	}
	return buf.String(), true, false
}

func wrapFencedCodeBlock(lines []string) string {
	body := strings.Join(lines, "\n")
	maxRun := 0
	cur := 0
	for _, r := range body {
		if r == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", max(3, maxRun+1))
	return fence + "\n" + body + "\n" + fence
}

func isMonospaceFont(fontFamily string) bool {
	switch strings.ToLower(strings.TrimSpace(fontFamily)) {
	case "courier new", "consolas", "roboto mono", "source code pro", "jetbrains mono", "menlo", "monaco":
		return true
	default:
		return false
	}
}

func splitOuterWhitespace(s string) (leading, core, trailing string) {
	trimmedLeft := strings.TrimLeftFunc(s, unicode.IsSpace)
	leading = s[:len(s)-len(trimmedLeft)]
	core = strings.TrimRightFunc(trimmedLeft, unicode.IsSpace)
	trailing = trimmedLeft[len(core):]
	return leading, core, trailing
}

func wrapInlineCode(s string) string {
	maxRun := 0
	cur := 0
	for _, r := range s {
		if r == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || (strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ")) {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

func formatTextRunMarkdown(content string, style *docsapi.TextStyle) string {
	if style == nil || content == "" {
		return content
	}
	isCode := style.WeightedFontFamily != nil && isMonospaceFont(style.WeightedFontFamily.FontFamily)
	hasLink := style.Link != nil && style.Link.Url != ""
	if !isCode && !style.Bold && !style.Italic && !style.Strikethrough && !hasLink {
		return content
	}

	leading, core, trailing := splitOuterWhitespace(content)
	if core == "" {
		return content
	}

	out := core
	if isCode {
		out = wrapInlineCode(out)
	} else {
		if style.Bold {
			out = "**" + out + "**"
		}
		if style.Italic {
			out = "*" + out + "*"
		}
		if style.Strikethrough {
			out = "~~" + out + "~~"
		}
	}
	if hasLink {
		out = fmt.Sprintf("[%s](%s)", out, style.Link.Url)
	}
	return leading + out + trailing
}
