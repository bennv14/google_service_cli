package docs

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	docsapi "google.golang.org/api/docs/v1"
)

// utf16Len returns the length of s in UTF-16 code units, matching Google Docs API indices.
func utf16Len(s string) int64 {
	var n int64
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// TextStyleSpan describes inline text formatting over UTF-16 offsets relative to CompiledDoc.Text.
type TextStyleSpan struct {
	StartOffset   int64
	EndOffset     int64
	Bold          bool
	Italic        bool
	Strikethrough bool
	Code          bool
	Muted         bool
	LinkURL       string
}

// ParagraphStyleSpan describes paragraph-level formatting over UTF-16 offsets relative to CompiledDoc.Text.
type ParagraphStyleSpan struct {
	StartOffset    int64
	EndOffset      int64
	NamedStyleType string
	Blockquote     bool
	CodeBlock      bool
	HorizontalRule bool
}

// ListSpan describes a contiguous top-level bullet or numbered list range.
type ListSpan struct {
	StartOffset  int64
	EndOffset    int64
	BulletPreset string
	RemovedTabs  int64
}

// CompiledCell holds compiled text and inline styles for a single GFM table cell.
type CompiledCell struct {
	Text       string
	TextStyles []TextStyleSpan
	IsHeader   bool
}

// CompiledTable holds table dimensions, cells, and pre-bullet UTF-16 insertion offset.
type CompiledTable struct {
	InsertOffset int64
	Rows         int64
	Cols         int64
	Cells        [][]CompiledCell
}

// CompiledDoc is the intermediate representation produced from Markdown or plain text.
type CompiledDoc struct {
	Text            string
	UTF16Length     int64
	TextStyles      []TextStyleSpan
	ParagraphStyles []ParagraphStyleSpan
	Lists           []ListSpan
	Tables          []CompiledTable
}

// BuildOpts configures Pass 1 request generation.
type BuildOpts struct {
	TabID           string
	LeadingNewline  bool
	TrailingNewline bool
	ClearBullets    bool
}

// CompilePlainText wraps literal unformatted text into a CompiledDoc.
func CompilePlainText(src string) CompiledDoc {
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return CompiledDoc{}
	}
	uLen := utf16Len(norm)
	return CompiledDoc{
		Text:        norm,
		UTF16Length: uLen,
		ParagraphStyles: []ParagraphStyleSpan{{
			StartOffset:    0,
			EndOffset:      uLen,
			NamedStyleType: "NORMAL_TEXT",
		}},
	}
}

// CompileMarkdown parses CommonMark + GFM Markdown into a CompiledDoc IR.
func CompileMarkdown(src string) CompiledDoc {
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return CompiledDoc{}
	}

	source := []byte(norm)
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))
	root := md.Parser().Parse(text.NewReader(source))

	c := &mdCompiler{source: source}
	for child := root.FirstChild(); child != nil; child = child.NextSibling() {
		c.compileBlock(child, false)
	}
	return CompiledDoc{
		Text:            c.buf.String(),
		UTF16Length:     c.offset,
		TextStyles:      c.textStyles,
		ParagraphStyles: c.paraStyles,
		Lists:           c.lists,
		Tables:          c.tables,
	}
}

type inlineStyle struct {
	bold          bool
	italic        bool
	strikethrough bool
	code          bool
	muted         bool
	linkURL       string
}

func (s inlineStyle) hasAny() bool {
	return s.bold || s.italic || s.strikethrough || s.code || s.muted || s.linkURL != ""
}

type mdCompiler struct {
	source      []byte
	buf         strings.Builder
	offset      int64
	hasBlocks   bool
	inTableCell bool
	textStyles  []TextStyleSpan
	paraStyles  []ParagraphStyleSpan
	lists       []ListSpan
	tables      []CompiledTable
}

func (c *mdCompiler) writeStr(s string) {
	if s == "" {
		return
	}
	c.buf.WriteString(s)
	c.offset += utf16Len(s)
}

func (c *mdCompiler) startNonTableBlock() {
	if c.hasBlocks {
		c.writeStr("\n")
	}
	c.hasBlocks = true
}

func (c *mdCompiler) compileBlock(n ast.Node, inBlockquote bool) {
	switch node := n.(type) {
	case *ast.Heading:
		c.startNonTableBlock()
		start := c.offset
		var baseStyle inlineStyle
		if inBlockquote {
			baseStyle.muted = true
		}
		c.compileInlineChildren(node, baseStyle)
		end := c.offset
		lvl := max(1, min(6, node.Level))
		c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
			StartOffset:    start,
			EndOffset:      end,
			NamedStyleType: fmt.Sprintf("HEADING_%d", lvl),
			Blockquote:     inBlockquote,
		})

	case *ast.Paragraph:
		c.startNonTableBlock()
		start := c.offset
		var baseStyle inlineStyle
		if inBlockquote {
			baseStyle.muted = true
		}
		c.compileInlineChildren(node, baseStyle)
		end := c.offset
		c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
			StartOffset:    start,
			EndOffset:      end,
			NamedStyleType: "NORMAL_TEXT",
			Blockquote:     inBlockquote,
		})

	case *ast.Blockquote:
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			c.compileBlock(child, true)
		}

	case *ast.FencedCodeBlock:
		c.compileCodeLines(node.Lines())

	case *ast.CodeBlock:
		c.compileCodeLines(node.Lines())

	case *ast.ThematicBreak:
		c.startNonTableBlock()
		pos := c.offset
		c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
			StartOffset:    pos,
			EndOffset:      pos,
			NamedStyleType: "NORMAL_TEXT",
			HorizontalRule: true,
		})

	case *ast.List:
		c.compileTopList(node, inBlockquote)

	case *extast.Table:
		c.compileTable(node)

	case *ast.HTMLBlock:
		c.startNonTableBlock()
		start := c.offset
		c.writeStr(strings.TrimSuffix(extractLines(node.Lines(), c.source), "\n"))
		c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
			StartOffset:    start,
			EndOffset:      c.offset,
			NamedStyleType: "NORMAL_TEXT",
			Blockquote:     inBlockquote,
		})

	default:
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			c.compileBlock(child, inBlockquote)
		}
	}
}

func (c *mdCompiler) compileCodeLines(lines *text.Segments) {
	c.startNonTableBlock()
	start := c.offset
	code := strings.TrimSuffix(extractLines(lines, c.source), "\n")
	c.writeStr(code)
	end := c.offset
	if end > start {
		c.textStyles = append(c.textStyles, TextStyleSpan{
			StartOffset: start,
			EndOffset:   end,
			Code:        true,
		})
	}
	c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
		StartOffset:    start,
		EndOffset:      end,
		NamedStyleType: "NORMAL_TEXT",
		CodeBlock:      true,
	})
}

func (c *mdCompiler) compileTopList(listNode *ast.List, inBlockquote bool) {
	preset := "BULLET_DISC_CIRCLE_SQUARE"
	if listNode.IsOrdered() {
		preset = "NUMBERED_DECIMAL_ALPHA_ROMAN"
	}

	var (
		runActive      bool
		runStart       int64
		runRemovedTabs int64
	)

	flushRun := func() {
		if !runActive {
			return
		}
		c.lists = append(c.lists, ListSpan{
			StartOffset:  runStart,
			EndOffset:    c.offset,
			BulletPreset: preset,
			RemovedTabs:  runRemovedTabs,
		})
		runActive = false
		runRemovedTabs = 0
	}

	var walkList func(ln *ast.List, depth int)
	walkList = func(ln *ast.List, depth int) {
		for item := ln.FirstChild(); item != nil; item = item.NextSibling() {
			if item.Kind() != ast.KindListItem {
				continue
			}
			for child := item.FirstChild(); child != nil; child = child.NextSibling() {
				switch ch := child.(type) {
				case *ast.List:
					walkList(ch, depth+1)
				case *ast.TextBlock, *ast.Paragraph:
					if !runActive {
						c.startNonTableBlock()
						runStart = c.offset
						runActive = true
					} else {
						c.writeStr("\n")
					}
					itemStart := c.offset
					if tabs := min(depth, 8); tabs > 0 {
						c.writeStr(strings.Repeat("\t", tabs))
						runRemovedTabs += int64(tabs)
					}
					var baseStyle inlineStyle
					if inBlockquote {
						baseStyle.muted = true
					}
					c.compileInlineChildren(ch, baseStyle)
					c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
						StartOffset:    itemStart,
						EndOffset:      c.offset,
						NamedStyleType: "NORMAL_TEXT",
						Blockquote:     inBlockquote,
					})
				default:
					flushRun()
					c.compileBlock(ch, inBlockquote)
				}
			}
		}
	}

	walkList(listNode, 0)
	flushRun()
}

func (c *mdCompiler) compileTable(tbl *extast.Table) {
	var (
		rows    [][]CompiledCell
		maxCols int
	)
	for rowNode := tbl.FirstChild(); rowNode != nil; rowNode = rowNode.NextSibling() {
		isHeader := rowNode.Kind() == extast.KindTableHeader
		if !isHeader && rowNode.Kind() != extast.KindTableRow {
			continue
		}
		var cells []CompiledCell
		for cellNode := rowNode.FirstChild(); cellNode != nil; cellNode = cellNode.NextSibling() {
			if cellNode.Kind() != extast.KindTableCell {
				continue
			}
			sub := &mdCompiler{source: c.source, inTableCell: true}
			sub.compileInlineChildren(cellNode, inlineStyle{})
			cells = append(cells, CompiledCell{
				Text:       sub.buf.String(),
				TextStyles: sub.textStyles,
				IsHeader:   isHeader,
			})
		}
		if len(cells) > maxCols {
			maxCols = len(cells)
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 || maxCols == 0 {
		return
	}
	for i := range rows {
		for len(rows[i]) < maxCols {
			rows[i] = append(rows[i], CompiledCell{IsHeader: i == 0})
		}
	}

	if c.hasBlocks {
		// Always separate from previous block (including a preceding table).
		c.writeStr("\n")
	}
	c.hasBlocks = true
	anchorOffset := c.offset
	// Give every table its own NORMAL_TEXT anchor paragraph so InsertTable
	// never splits a following heading or bulleted paragraph.
	c.paraStyles = append(c.paraStyles, ParagraphStyleSpan{
		StartOffset:    anchorOffset,
		EndOffset:      anchorOffset,
		NamedStyleType: "NORMAL_TEXT",
	})
	c.tables = append(c.tables, CompiledTable{
		InsertOffset: anchorOffset,
		Rows:         int64(len(rows)),
		Cols:         int64(maxCols),
		Cells:        rows,
	})
}

func (c *mdCompiler) compileInlineChildren(parent ast.Node, style inlineStyle) {
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *ast.Text:
			val := string(node.Segment.Value(c.source))
			c.emitStyled(val, style)
			if node.HardLineBreak() {
				c.emitStyled("\v", style)
			} else if node.SoftLineBreak() {
				c.emitStyled(" ", style)
			}

		case *ast.String:
			c.emitStyled(string(node.Value), style)

		case *ast.CodeSpan:
			codeStyle := style
			codeStyle.code = true
			c.emitStyled(collectNodeText(node, c.source), codeStyle)

		case *ast.Emphasis:
			next := style
			if node.Level >= 2 {
				next.bold = true
			} else {
				next.italic = true
			}
			c.compileInlineChildren(node, next)

		case *extast.Strikethrough:
			next := style
			next.strikethrough = true
			c.compileInlineChildren(node, next)

		case *extast.TaskCheckBox:
			label := "[ ]"
			if node.IsChecked {
				label = "[x]"
			}
			if node.NextSibling() != nil {
				label += " "
			}
			c.emitStyled(label, style)

		case *ast.Link:
			next := style
			next.linkURL = string(node.Destination)
			c.compileInlineChildren(node, next)

		case *ast.AutoLink:
			next := style
			next.linkURL = string(node.URL(c.source))
			c.emitStyled(string(node.Label(c.source)), next)

		case *ast.RawHTML:
			raw := extractLines(node.Segments, c.source)
			lower := strings.ToLower(strings.TrimSpace(raw))
			if lower == "<br>" || lower == "<br/>" || lower == "<br />" {
				if c.inTableCell {
					c.emitStyled("\n", style)
				} else {
					c.emitStyled("\v", style)
				}
			} else {
				c.emitStyled(raw, style)
			}

		default:
			c.compileInlineChildren(child, style)
		}
	}
}

func (c *mdCompiler) emitStyled(s string, style inlineStyle) {
	if s == "" {
		return
	}
	start := c.offset
	c.writeStr(s)
	end := c.offset
	if style.hasAny() && end > start {
		c.textStyles = append(c.textStyles, TextStyleSpan{
			StartOffset:   start,
			EndOffset:     end,
			Bold:          style.bold,
			Italic:        style.italic,
			Strikethrough: style.strikethrough,
			Code:          style.code,
			Muted:         style.muted,
			LinkURL:       style.linkURL,
		})
	}
}

func extractLines(segs *text.Segments, source []byte) string {
	if segs == nil {
		return ""
	}
	var b strings.Builder
	for i := range segs.Len() {
		seg := segs.At(i)
		b.Write(seg.Value(source))
	}
	return b.String()
}

func collectNodeText(n ast.Node, source []byte) string {
	var b strings.Builder
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if t, ok := child.(*ast.Text); ok {
			b.Write(t.Segment.Value(source))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
			}
		} else {
			b.WriteString(collectNodeText(child, source))
		}
	}
	return b.String()
}

func makeTextStyleRequest(startIdx, endIdx int64, tabID string, span TextStyleSpan) *docsapi.Request {
	ts := &docsapi.TextStyle{}
	var fields []string
	if span.Bold {
		ts.Bold = true
		fields = append(fields, "bold")
	}
	if span.Italic {
		ts.Italic = true
		fields = append(fields, "italic")
	}
	if span.Strikethrough {
		ts.Strikethrough = true
		fields = append(fields, "strikethrough")
	}
	if span.Code {
		ts.WeightedFontFamily = &docsapi.WeightedFontFamily{FontFamily: "Roboto Mono"}
		ts.BackgroundColor = &docsapi.OptionalColor{
			Color: &docsapi.Color{RgbColor: &docsapi.RgbColor{Red: 0.94, Green: 0.94, Blue: 0.94}},
		}
		fields = append(fields, "weightedFontFamily", "backgroundColor")
	}
	if span.Muted {
		ts.ForegroundColor = &docsapi.OptionalColor{
			Color: &docsapi.Color{RgbColor: &docsapi.RgbColor{Red: 0.35, Green: 0.35, Blue: 0.35}},
		}
		fields = append(fields, "foregroundColor")
	}
	if span.LinkURL != "" {
		ts.Link = &docsapi.Link{Url: span.LinkURL}
		fields = append(fields, "link")
	}
	if len(fields) == 0 {
		return nil
	}
	return &docsapi.Request{
		UpdateTextStyle: &docsapi.UpdateTextStyleRequest{
			Range:     &docsapi.Range{StartIndex: startIdx, EndIndex: endIdx, TabId: tabID},
			TextStyle: ts,
			Fields:    strings.Join(fields, ","),
		},
	}
}

const (
	paragraphStyleResetFields    = "namedStyleType,indentStart,indentFirstLine,borderLeft,borderBottom"
	baselineTextStyleResetFields = "bold,italic,strikethrough,underline,weightedFontFamily,backgroundColor,foregroundColor,link"
)

func makeBaselineTextStyleResetRequest(startIdx, endIdx int64, tabID string) *docsapi.Request {
	return &docsapi.Request{
		UpdateTextStyle: &docsapi.UpdateTextStyleRequest{
			Range:     &docsapi.Range{StartIndex: startIdx, EndIndex: endIdx, TabId: tabID},
			TextStyle: &docsapi.TextStyle{},
			Fields:    baselineTextStyleResetFields,
		},
	}
}

func makeParagraphStyleRequest(startIdx, endIdx int64, tabID string, span ParagraphStyleSpan) *docsapi.Request {
	ps := &docsapi.ParagraphStyle{
		NamedStyleType: span.NamedStyleType,
	}
	if span.Blockquote {
		ps.IndentStart = &docsapi.Dimension{Magnitude: 18, Unit: "PT"}
		ps.BorderLeft = &docsapi.ParagraphBorder{
			Color:     &docsapi.OptionalColor{Color: &docsapi.Color{RgbColor: &docsapi.RgbColor{Red: 0.75, Green: 0.75, Blue: 0.75}}},
			Width:     &docsapi.Dimension{Magnitude: 2.25, Unit: "PT"},
			Padding:   &docsapi.Dimension{Magnitude: 8, Unit: "PT"},
			DashStyle: "SOLID",
		}
	} else if span.CodeBlock {
		ps.IndentStart = &docsapi.Dimension{Magnitude: 18, Unit: "PT"}
	}
	if span.HorizontalRule {
		ps.BorderBottom = &docsapi.ParagraphBorder{
			Color:     &docsapi.OptionalColor{Color: &docsapi.Color{RgbColor: &docsapi.RgbColor{Red: 0.75, Green: 0.75, Blue: 0.75}}},
			Width:     &docsapi.Dimension{Magnitude: 1, Unit: "PT"},
			Padding:   &docsapi.Dimension{Magnitude: 4, Unit: "PT"},
			DashStyle: "SOLID",
		}
	}
	return &docsapi.Request{
		UpdateParagraphStyle: &docsapi.UpdateParagraphStyleRequest{
			Range:          &docsapi.Range{StartIndex: startIdx, EndIndex: endIdx, TabId: tabID},
			ParagraphStyle: ps,
			Fields:         paragraphStyleResetFields,
		},
	}
}

// BuildPass1Requests emits Pass 1 requests in deterministic order:
// 1. InsertText (if non-empty)
// 2. DeleteParagraphBullets (if ClearBullets is set on a bulleted insertion boundary)
// 3. UpdateParagraphStyle & baseline/span UpdateTextStyle (pre-bullet UTF-16 ranges)
// 4. CreateParagraphBullets in descending StartOffset order
// 5. InsertTable in descending adjusted index order
func BuildPass1Requests(compiled CompiledDoc, baseIndex int64, opts BuildOpts) ([]*docsapi.Request, int64) {
	if compiled.Text == "" && len(compiled.ParagraphStyles) == 0 && len(compiled.Tables) == 0 {
		return nil, 0
	}

	var fullText strings.Builder
	contentBase := baseIndex
	if opts.LeadingNewline {
		fullText.WriteByte('\n')
		contentBase++
	}
	fullText.WriteString(compiled.Text)
	if opts.TrailingNewline {
		fullText.WriteByte('\n')
	}

	textToInsert := fullText.String()
	insertedLen := utf16Len(textToInsert)

	var reqs []*docsapi.Request
	if textToInsert != "" {
		reqs = append(reqs, &docsapi.Request{
			InsertText: &docsapi.InsertTextRequest{
				Location: &docsapi.Location{Index: baseIndex, TabId: opts.TabID},
				Text:     textToInsert,
			},
		})
	}

	if opts.ClearBullets {
		reqs = append(reqs, &docsapi.Request{
			DeleteParagraphBullets: &docsapi.DeleteParagraphBulletsRequest{
				Range: &docsapi.Range{
					StartIndex: contentBase,
					EndIndex:   contentBase + compiled.UTF16Length + 1,
					TabId:      opts.TabID,
				},
			},
		})
	}

	for _, span := range compiled.ParagraphStyles {
		reqs = append(reqs, makeParagraphStyleRequest(contentBase+span.StartOffset, contentBase+span.EndOffset+1, opts.TabID, span))
	}

	if compiled.UTF16Length > 0 {
		reqs = append(reqs, makeBaselineTextStyleResetRequest(contentBase, contentBase+compiled.UTF16Length, opts.TabID))
	}

	for _, span := range compiled.TextStyles {
		if req := makeTextStyleRequest(contentBase+span.StartOffset, contentBase+span.EndOffset, opts.TabID, span); req != nil {
			reqs = append(reqs, req)
		}
	}

	listsDesc := slices.Clone(compiled.Lists)
	slices.SortFunc(listsDesc, func(a, b ListSpan) int {
		return cmp.Compare(b.StartOffset, a.StartOffset)
	})
	for _, lst := range listsDesc {
		reqs = append(reqs, &docsapi.Request{
			CreateParagraphBullets: &docsapi.CreateParagraphBulletsRequest{
				Range: &docsapi.Range{
					StartIndex: contentBase + lst.StartOffset,
					EndIndex:   contentBase + lst.EndOffset + 1,
					TabId:      opts.TabID,
				},
				BulletPreset: lst.BulletPreset,
			},
		})
	}

	type tableInsert struct {
		idx  int64
		rows int64
		cols int64
	}
	var inserts []tableInsert
	for _, tbl := range compiled.Tables {
		var removedBefore int64
		for _, lst := range compiled.Lists {
			if lst.EndOffset <= tbl.InsertOffset {
				removedBefore += lst.RemovedTabs
			}
		}
		inserts = append(inserts, tableInsert{
			idx:  contentBase + tbl.InsertOffset - removedBefore,
			rows: tbl.Rows,
			cols: tbl.Cols,
		})
	}
	slices.SortFunc(inserts, func(a, b tableInsert) int {
		return cmp.Compare(b.idx, a.idx)
	})
	for _, ins := range inserts {
		reqs = append(reqs, &docsapi.Request{
			InsertTable: &docsapi.InsertTableRequest{
				Location: &docsapi.Location{Index: ins.idx, TabId: opts.TabID},
				Rows:     ins.rows,
				Columns:  ins.cols,
			},
		})
	}

	return reqs, insertedLen
}

func countTablesBefore(body *docsapi.Body, beforeIndex int64) int {
	if body == nil {
		return 0
	}
	count := 0
	for _, elem := range body.Content {
		if elem.Table != nil && elem.StartIndex < beforeIndex {
			count++
		}
	}
	return count
}

// BuildPass2TableRequests populates newly inserted tables in descending cell-index order.
func BuildPass2TableRequests(compiled CompiledDoc, preTableCount int, postTab *ResolvedTab, tabID string) ([]*docsapi.Request, error) {
	if len(compiled.Tables) == 0 {
		return nil, nil
	}
	if postTab == nil || postTab.Body == nil {
		return nil, fmt.Errorf("cannot populate tables: post-write tab body is empty")
	}

	var docTables []*docsapi.Table
	for _, elem := range postTab.Body.Content {
		if elem.Table != nil {
			docTables = append(docTables, elem.Table)
		}
	}
	if preTableCount+len(compiled.Tables) > len(docTables) {
		return nil, fmt.Errorf("expected at least %d tables in document after Pass 1, found %d", preTableCount+len(compiled.Tables), len(docTables))
	}

	type cellWrite struct {
		startIndex int64
		cell       CompiledCell
	}
	var writes []cellWrite

	for k, cTbl := range compiled.Tables {
		dTbl := docTables[preTableCount+k]
		for r, row := range cTbl.Cells {
			if r >= len(dTbl.TableRows) {
				break
			}
			dRow := dTbl.TableRows[r]
			for c, cell := range row {
				if c >= len(dRow.TableCells) || cell.Text == "" {
					continue
				}
				dCell := dRow.TableCells[c]
				startIdx := dCell.StartIndex + 1
				if len(dCell.Content) > 0 {
					startIdx = dCell.Content[0].StartIndex
				}
				writes = append(writes, cellWrite{startIndex: startIdx, cell: cell})
			}
		}
	}

	slices.SortFunc(writes, func(a, b cellWrite) int {
		return cmp.Compare(b.startIndex, a.startIndex)
	})

	var reqs []*docsapi.Request
	for _, w := range writes {
		reqs = append(reqs, &docsapi.Request{
			InsertText: &docsapi.InsertTextRequest{
				Location: &docsapi.Location{Index: w.startIndex, TabId: tabID},
				Text:     w.cell.Text,
			},
		})
		if w.cell.IsHeader {
			reqs = append(reqs, makeTextStyleRequest(w.startIndex, w.startIndex+utf16Len(w.cell.Text), tabID, TextStyleSpan{Bold: true}))
		}
		for _, span := range w.cell.TextStyles {
			if req := makeTextStyleRequest(w.startIndex+span.StartOffset, w.startIndex+span.EndOffset, tabID, span); req != nil {
				reqs = append(reqs, req)
			}
		}
	}
	return reqs, nil
}
