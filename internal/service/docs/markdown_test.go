// internal/service/docs/markdown_test.go
package docs

import (
	"strings"
	"testing"

	docsapi "google.golang.org/api/docs/v1"
)

func TestUTF16Len(t *testing.T) {
	if got := utf16Len("abc"); got != 3 {
		t.Fatalf("utf16Len(abc) = %d, want 3", got)
	}
	// Vietnamese diacritics are BMP (1 UTF-16 unit each).
	if got := utf16Len("Xin chào"); got != 8 {
		t.Fatalf("utf16Len(Xin chào) = %d, want 8", got)
	}
	// Surrogate-pair emoji 🚀 (U+1F680) is 2 UTF-16 code units.
	if got := utf16Len("🚀a"); got != 3 {
		t.Fatalf("utf16Len(🚀a) = %d, want 3", got)
	}
}

func TestCompilePlainText(t *testing.T) {
	if got := CompilePlainText("\r\n"); got.Text != "" || got.UTF16Length != 0 || len(got.ParagraphStyles) != 0 {
		t.Fatalf("empty CompilePlainText = %+v, want empty", got)
	}
	got := CompilePlainText("Xin chào\r\n🚀\n")
	if got.Text != "Xin chào\n🚀" {
		t.Fatalf("Text = %q, want %q", got.Text, "Xin chào\n🚀")
	}
	if got.UTF16Length != 11 {
		t.Fatalf("UTF16Length = %d, want 11", got.UTF16Length)
	}
	if len(got.ParagraphStyles) != 1 || got.ParagraphStyles[0].NamedStyleType != "NORMAL_TEXT" {
		t.Fatalf("ParagraphStyles = %+v, want single NORMAL_TEXT", got.ParagraphStyles)
	}
}

func TestCompileMarkdownUTF16AndStyles(t *testing.T) {
	src := "# Xin chào 🚀\n\nHi **bold** *it* ~~del~~ `code` [link](https://example.com)\n\n> Quoted\n\n```go\nfmt.Println(1)\n```\n\n---\n"
	c := CompileMarkdown(src)

	if c.UTF16Length != utf16Len(c.Text) {
		t.Fatalf("UTF16Length=%d != utf16Len(Text)=%d", c.UTF16Length, utf16Len(c.Text))
	}

	// Heading 1 "Xin chào 🚀" is 11 UTF-16 code units (9 + 2 for 🚀).
	if len(c.ParagraphStyles) < 5 {
		t.Fatalf("expected >= 5 paragraph styles, got %+v", c.ParagraphStyles)
	}
	if c.ParagraphStyles[0].NamedStyleType != "HEADING_1" || c.ParagraphStyles[0].StartOffset != 0 || c.ParagraphStyles[0].EndOffset != 11 {
		t.Fatalf("heading style = %+v, want HEADING_1 [0, 11)", c.ParagraphStyles[0])
	}

	// Verify exact UTF-16 range of "bold" after "Xin chào 🚀\nHi " (11 + 1 + 3 = 15..19).
	var foundBold, foundItalic, foundStrike, foundCode, foundLink, foundMuted bool
	for _, ts := range c.TextStyles {
		if ts.Bold && ts.StartOffset == 15 && ts.EndOffset == 19 {
			foundBold = true
		}
		if ts.Italic {
			foundItalic = true
		}
		if ts.Strikethrough {
			foundStrike = true
		}
		if ts.Code {
			foundCode = true
		}
		if ts.LinkURL == "https://example.com" {
			foundLink = true
		}
		if ts.Muted {
			foundMuted = true
		}
	}
	if !foundBold || !foundItalic || !foundStrike || !foundCode || !foundLink || !foundMuted {
		t.Fatalf("missing expected text styles: bold=%v italic=%v strike=%v code=%v link=%v muted=%v\nspans=%+v",
			foundBold, foundItalic, foundStrike, foundCode, foundLink, foundMuted, c.TextStyles)
	}

	// Verify blockquote, code block, and horizontal rule paragraph styles.
	var foundBQ, foundCB, foundHR bool
	for _, ps := range c.ParagraphStyles {
		if ps.Blockquote {
			foundBQ = true
		}
		if ps.CodeBlock {
			foundCB = true
		}
		if ps.HorizontalRule {
			foundHR = true
		}
	}
	if !foundBQ || !foundCB || !foundHR {
		t.Fatalf("missing paragraph styles: bq=%v cb=%v hr=%v", foundBQ, foundCB, foundHR)
	}
}

func TestBuildPass1OrderingBulletsAndTables(t *testing.T) {
	src := "- First\n  - Nested\n\nParagraph\n\n1. Step A\n   1. Step A1\n\n| H1 | H2 |\n| --- | --- |\n| v1 | **v2** |\n\nAfter\n"
	compiled := CompileMarkdown(src)

	if len(compiled.Lists) != 2 {
		t.Fatalf("expected 2 lists, got %d: %+v", len(compiled.Lists), compiled.Lists)
	}
	if compiled.Lists[0].RemovedTabs != 1 || compiled.Lists[1].RemovedTabs != 1 {
		t.Fatalf("expected 1 removed tab per list, got %+v", compiled.Lists)
	}
	if len(compiled.Tables) != 1 || compiled.Tables[0].Rows != 2 || compiled.Tables[0].Cols != 2 {
		t.Fatalf("unexpected compiled tables: %+v", compiled.Tables)
	}

	reqs, insertedLen := BuildPass1Requests(compiled, 1, BuildOpts{TabID: "t.0"})
	if insertedLen != compiled.UTF16Length {
		t.Fatalf("insertedLen = %d, want %d", insertedLen, compiled.UTF16Length)
	}

	// Verify strict Pass 1 ordering:
	// 1. InsertText first
	// 2. UpdateTextStyle / UpdateParagraphStyle before CreateParagraphBullets
	// 3. CreateParagraphBullets in descending StartIndex order
	// 4. InsertTable last, with adjusted index accounting for 2 removed tabs.
	if reqs[0].InsertText == nil || reqs[0].InsertText.Location.Index != 1 || reqs[0].InsertText.Location.TabId != "t.0" {
		t.Fatalf("first request must be InsertText at index 1 on tab t.0, got %+v", reqs[0])
	}

	var (
		seenBullet      bool
		seenTable       bool
		prevBulletStart int64 = 1<<62 - 1
		tableIdx        int64 = -1
	)
	for _, r := range reqs[1:] {
		if r.UpdateTextStyle != nil || r.UpdateParagraphStyle != nil {
			if seenBullet || seenTable {
				t.Fatal("style request emitted after bullets/tables")
			}
		}
		if r.CreateParagraphBullets != nil {
			if seenTable {
				t.Fatal("bullet request emitted after table")
			}
			seenBullet = true
			if r.CreateParagraphBullets.Range.StartIndex >= prevBulletStart {
				t.Fatalf("CreateParagraphBullets not in descending order: prev=%d cur=%d", prevBulletStart, r.CreateParagraphBullets.Range.StartIndex)
			}
			prevBulletStart = r.CreateParagraphBullets.Range.StartIndex
		}
		if r.InsertTable != nil {
			seenTable = true
			tableIdx = r.InsertTable.Location.Index
		}
	}

	wantTableIdx := int64(1) + compiled.Tables[0].InsertOffset - 2
	if tableIdx != wantTableIdx {
		t.Fatalf("InsertTable index = %d, want %d (raw offset=%d minus 2 tabs)", tableIdx, wantTableIdx, compiled.Tables[0].InsertOffset)
	}
}

func TestCountTablesBefore(t *testing.T) {
	if got := countTablesBefore(nil, 10); got != 0 {
		t.Fatalf("countTablesBefore(nil) = %d, want 0", got)
	}
	body := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			{StartIndex: 1, EndIndex: 10, Table: &docsapi.Table{Rows: 1, Columns: 1}},
			{StartIndex: 11, EndIndex: 15, Paragraph: &docsapi.Paragraph{}},
			{StartIndex: 20, EndIndex: 40, Table: &docsapi.Table{Rows: 2, Columns: 2}},
		},
	}
	if got := countTablesBefore(body, 20); got != 1 {
		t.Fatalf("countTablesBefore(body, 20) = %d, want 1", got)
	}
	if got := countTablesBefore(body, 25); got != 2 {
		t.Fatalf("countTablesBefore(body, 25) = %d, want 2", got)
	}
}

func TestBuildPass2TableRequestsDescendingCells(t *testing.T) {
	compiled := CompileMarkdown("| H1 | H2 |\n| --- | --- |\n| c1 | **c2** |\n")
	postTab := &ResolvedTab{
		TabID: "t.0",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				// Pre-existing table before baseIndex should be skipped (preTableCount=1).
				{StartIndex: 1, EndIndex: 10, Table: &docsapi.Table{Rows: 1, Columns: 1}},
				// Newly inserted table.
				{
					StartIndex: 20, EndIndex: 60,
					Table: &docsapi.Table{
						Rows: 2, Columns: 2,
						TableRows: []*docsapi.TableRow{
							{TableCells: []*docsapi.TableCell{
								{StartIndex: 22, Content: []*docsapi.StructuralElement{{StartIndex: 23, EndIndex: 24}}},
								{StartIndex: 25, Content: []*docsapi.StructuralElement{{StartIndex: 26, EndIndex: 27}}},
							}},
							{TableCells: []*docsapi.TableCell{
								{StartIndex: 30, Content: []*docsapi.StructuralElement{{StartIndex: 31, EndIndex: 32}}},
								{StartIndex: 33, Content: []*docsapi.StructuralElement{{StartIndex: 34, EndIndex: 35}}},
							}},
						},
					},
				},
			},
		},
	}

	reqs, err := BuildPass2TableRequests(compiled, 1, postTab, "t.0")
	if err != nil {
		t.Fatalf("BuildPass2TableRequests error: %v", err)
	}

	var insertOrder []int64
	for _, r := range reqs {
		if r.InsertText != nil {
			insertOrder = append(insertOrder, r.InsertText.Location.Index)
		}
	}
	wantOrder := []int64{34, 31, 26, 23}
	if len(insertOrder) != len(wantOrder) {
		t.Fatalf("insertOrder = %v, want %v", insertOrder, wantOrder)
	}
	for i := range wantOrder {
		if insertOrder[i] != wantOrder[i] {
			t.Fatalf("insertOrder = %v, want %v", insertOrder, wantOrder)
		}
	}

	// Header cells should emit Bold UpdateTextStyle, and **c2** should emit Bold on its span.
	var boldCount int
	for _, r := range reqs {
		if r.UpdateTextStyle != nil && r.UpdateTextStyle.TextStyle.Bold {
			boldCount++
		}
	}
	if boldCount != 3 { // H1, H2, and **c2**
		t.Fatalf("expected 3 bold requests (2 headers + **c2**), got %d", boldCount)
	}
}

func TestBuildPass1LeadingTrailingNewlinesAndEmpty(t *testing.T) {
	empty := CompileMarkdown("   \n\t\n")
	if empty.Text != "" || empty.UTF16Length != 0 {
		t.Fatalf("empty markdown should yield empty CompiledDoc, got %+v", empty)
	}
	reqs, n := BuildPass1Requests(empty, 5, BuildOpts{TabID: "t.0"})
	if len(reqs) != 0 || n != 0 {
		t.Fatalf("empty BuildPass1Requests = (%d reqs, %d len), want (0, 0)", len(reqs), n)
	}

	doc := CompilePlainText("hello")
	reqs, n = BuildPass1Requests(doc, 10, BuildOpts{
		TabID:           "t.1",
		LeadingNewline:  true,
		TrailingNewline: true,
	})
	if n != 7 { // "\nhello\n"
		t.Fatalf("insertedLen = %d, want 7", n)
	}
	if reqs[0].InsertText.Text != "\nhello\n" || reqs[0].InsertText.Location.Index != 10 {
		t.Fatalf("InsertText = %+v", reqs[0].InsertText)
	}
	// ParagraphStyle starts at contentBase (10 + 1 = 11) and ends at 11 + 5 + 1 = 17.
	if reqs[1].UpdateParagraphStyle == nil ||
		reqs[1].UpdateParagraphStyle.Range.StartIndex != 11 ||
		reqs[1].UpdateParagraphStyle.Range.EndIndex != 17 {
		t.Fatalf("ParagraphStyle range = %+v, want [11, 17)", reqs[1].UpdateParagraphStyle)
	}
}

func TestBuildPass2TableRequestsErrors(t *testing.T) {
	compiled := CompileMarkdown("| A |\n| - |\n| 1 |\n")
	if _, err := BuildPass2TableRequests(compiled, 0, nil, "t.0"); err == nil {
		t.Fatal("expected error for nil postTab")
	}
	postTab := &ResolvedTab{TabID: "t.0", Body: &docsapi.Body{}}
	if _, err := BuildPass2TableRequests(compiled, 0, postTab, "t.0"); err == nil {
		t.Fatal("expected error when document has fewer tables than expected")
	}
	if reqs, err := BuildPass2TableRequests(CompiledDoc{}, 0, nil, "t.0"); err != nil || reqs != nil {
		t.Fatalf("no tables should return (nil, nil), got (%v, %v)", reqs, err)
	}
}

func TestCompileMarkdownListWithHeadingItem(t *testing.T) {
	compiled := CompileMarkdown("- # Heading\n- Second\n")
	if compiled.Text != "Heading\nSecond" {
		t.Fatalf("Text = %q, want %q", compiled.Text, "Heading\nSecond")
	}
	if len(compiled.ParagraphStyles) != 2 {
		t.Fatalf("ParagraphStyles = %+v, want 2 spans", compiled.ParagraphStyles)
	}
	if compiled.ParagraphStyles[0].NamedStyleType != "HEADING_1" ||
		compiled.ParagraphStyles[0].StartOffset != 0 ||
		compiled.ParagraphStyles[0].EndOffset != 7 {
		t.Fatalf("first paragraph style = %+v, want HEADING_1 [0, 7)", compiled.ParagraphStyles[0])
	}
	if compiled.ParagraphStyles[1].NamedStyleType != "NORMAL_TEXT" ||
		compiled.ParagraphStyles[1].StartOffset != 8 ||
		compiled.ParagraphStyles[1].EndOffset != 14 {
		t.Fatalf("second paragraph style = %+v, want NORMAL_TEXT [8, 14)", compiled.ParagraphStyles[1])
	}
	if len(compiled.Lists) != 1 || compiled.Lists[0].StartOffset != 8 || compiled.Lists[0].EndOffset != 14 {
		t.Fatalf("Lists = %+v, want single ListSpan [8, 14)", compiled.Lists)
	}

	reqs, _ := BuildPass1Requests(compiled, 1, BuildOpts{TabID: "t.0"})
	var bulletReqs []*docsapi.CreateParagraphBulletsRequest
	for _, r := range reqs {
		if r.CreateParagraphBullets != nil {
			bulletReqs = append(bulletReqs, r.CreateParagraphBullets)
		}
	}
	if len(bulletReqs) != 1 {
		t.Fatalf("expected 1 CreateParagraphBullets request, got %d", len(bulletReqs))
	}
	// "Second" is at offsets [8, 14); with baseIndex=1, range is [9, 16) and never covers "Heading" [1, 8).
	if bulletReqs[0].Range.StartIndex != 9 || bulletReqs[0].Range.EndIndex != 16 {
		t.Fatalf("CreateParagraphBullets range = [%d, %d), want [9, 16)",
			bulletReqs[0].Range.StartIndex, bulletReqs[0].Range.EndIndex)
	}
}

func TestBuildPass1IntraListTableWithNestedItem(t *testing.T) {
	src := "- First\n  - Nested\n\n  | H1 | H2 |\n  | --- | --- |\n  | v1 | v2 |\n\n- After\n"
	compiled := CompileMarkdown(src)

	if len(compiled.Tables) != 1 {
		t.Fatalf("expected 1 table, got %d: %+v", len(compiled.Tables), compiled.Tables)
	}
	if len(compiled.Lists) != 2 {
		t.Fatalf("expected 2 split ListSpans around intra-list table, got %d: %+v", len(compiled.Lists), compiled.Lists)
	}
	tblOffset := compiled.Tables[0].InsertOffset
	if compiled.Lists[0].RemovedTabs != 1 || compiled.Lists[0].EndOffset > tblOffset {
		t.Fatalf("first ListSpan = %+v, want RemovedTabs=1 and EndOffset <= %d", compiled.Lists[0], tblOffset)
	}
	if compiled.Lists[1].StartOffset < tblOffset {
		t.Fatalf("second ListSpan = %+v, want StartOffset >= %d", compiled.Lists[1], tblOffset)
	}

	const baseIndex int64 = 1
	reqs, _ := BuildPass1Requests(compiled, baseIndex, BuildOpts{TabID: "t.0"})

	var (
		bulletReqs []*docsapi.CreateParagraphBulletsRequest
		tableIdx   int64 = -1
	)
	for _, r := range reqs {
		if r.CreateParagraphBullets != nil {
			bulletReqs = append(bulletReqs, r.CreateParagraphBullets)
		}
		if r.InsertTable != nil {
			tableIdx = r.InsertTable.Location.Index
		}
	}
	if len(bulletReqs) != 2 {
		t.Fatalf("expected 2 CreateParagraphBullets requests, got %d", len(bulletReqs))
	}
	// Neither bullet range may span across the pre-bullet table InsertOffset.
	preBulletTableIdx := baseIndex + tblOffset
	for _, br := range bulletReqs {
		if br.Range.StartIndex < preBulletTableIdx && br.Range.EndIndex > preBulletTableIdx {
			t.Fatalf("CreateParagraphBullets range [%d, %d) spans across table offset %d",
				br.Range.StartIndex, br.Range.EndIndex, preBulletTableIdx)
		}
	}

	wantTableIdx := baseIndex + tblOffset - 1
	if tableIdx != wantTableIdx {
		t.Fatalf("InsertTable index = %d, want %d (raw offset=%d minus 1 removed tab)", tableIdx, wantTableIdx, tblOffset)
	}
}

func TestCompileMarkdownTableAnchorBeforeHeadingAndList(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantNext  string
		checkList bool
	}{
		{
			name:     "heading table heading",
			src:      "# Title\n\n| A |\n| - |\n| 1 |\n\n## Section\n",
			wantNext: "HEADING_2",
		},
		{
			name:     "table first before heading",
			src:      "| A |\n| - |\n| 1 |\n\n## Section\n",
			wantNext: "HEADING_2",
		},
		{
			name:      "table before bullet list",
			src:       "| A |\n| - |\n| 1 |\n\n- Item 1\n",
			checkList: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := CompileMarkdown(tc.src)
			if len(c.Tables) != 1 {
				t.Fatalf("expected 1 table, got %+v", c.Tables)
			}
			tblOffset := c.Tables[0].InsertOffset

			// Table must have its own dedicated NORMAL_TEXT anchor paragraph at [tblOffset, tblOffset].
			var foundAnchor bool
			for _, ps := range c.ParagraphStyles {
				if ps.StartOffset == tblOffset && ps.EndOffset == tblOffset && ps.NamedStyleType == "NORMAL_TEXT" {
					foundAnchor = true
				}
				if tc.wantNext != "" && ps.NamedStyleType == tc.wantNext {
					if ps.StartOffset <= tblOffset {
						t.Fatalf("following %s starts at %d <= table InsertOffset %d (would split heading)", tc.wantNext, ps.StartOffset, tblOffset)
					}
				}
			}
			if !foundAnchor {
				t.Fatalf("missing NORMAL_TEXT anchor ParagraphStyle at offset %d; styles=%+v", tblOffset, c.ParagraphStyles)
			}
			if tc.checkList {
				if len(c.Lists) != 1 || c.Lists[0].StartOffset <= tblOffset {
					t.Fatalf("following list starts at %+v <= table InsertOffset %d (would split bullet)", c.Lists, tblOffset)
				}
			}
		})
	}

	// Table-only input inserted before another heading (TrailingNewline=true) must reset
	// its anchor paragraph to NORMAL_TEXT so it does not inherit the next heading's style.
	tableOnly := CompileMarkdown("| A |\n| - |\n| 1 |\n")
	reqs, n := BuildPass1Requests(tableOnly, 10, BuildOpts{TabID: "t.0", TrailingNewline: true})
	if n != 1 {
		t.Fatalf("table-only TrailingNewline insertedLen = %d, want 1", n)
	}
	var foundAnchorStyle, foundTable bool
	for _, r := range reqs {
		if r.UpdateParagraphStyle != nil &&
			r.UpdateParagraphStyle.Range.StartIndex == 10 &&
			r.UpdateParagraphStyle.Range.EndIndex == 11 &&
			r.UpdateParagraphStyle.ParagraphStyle.NamedStyleType == "NORMAL_TEXT" {
			foundAnchorStyle = true
		}
		if r.InsertTable != nil && r.InsertTable.Location.Index == 10 {
			foundTable = true
		}
	}
	if !foundAnchorStyle || !foundTable {
		t.Fatalf("expected NORMAL_TEXT anchor [10,11) and InsertTable at 10; reqs=%+v", reqs)
	}
}

func TestMakeParagraphStyleAlwaysClearsBordersAndIndent(t *testing.T) {
	compiled := CompileMarkdown("Plain paragraph\n\n# Heading\n")
	reqs, _ := BuildPass1Requests(compiled, 1, BuildOpts{TabID: "t.0"})
	var styleCount int
	for _, r := range reqs {
		if r.UpdateParagraphStyle == nil {
			continue
		}
		styleCount++
		fields := r.UpdateParagraphStyle.Fields
		for _, want := range []string{"namedStyleType", "indentStart", "borderLeft", "borderBottom"} {
			if !containsCSVField(fields, want) {
				t.Fatalf("UpdateParagraphStyle.Fields = %q, missing %q", fields, want)
			}
		}
		ps := r.UpdateParagraphStyle.ParagraphStyle
		if ps.IndentStart != nil || ps.BorderLeft != nil || ps.BorderBottom != nil {
			t.Fatalf("expected nil indent/borders on normal/heading paragraph, got %+v", ps)
		}
	}
	if styleCount != 2 {
		t.Fatalf("expected 2 UpdateParagraphStyle requests, got %d", styleCount)
	}
}

func containsCSVField(fields, want string) bool {
	for _, part := range splitComma(fields) {
		if part == want {
			return true
		}
	}
	return false
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}

func TestCompileMarkdownGFMTaskListCheckboxes(t *testing.T) {
	src := "- [ ] Todo item\n- [x] Done item\n- [X] Upper done\n- [ ]\n"
	c := CompileMarkdown(src)
	want := "[ ] Todo item\n[x] Done item\n[x] Upper done\n[ ]"
	if c.Text != want {
		t.Fatalf("task list Text = %q, want %q", c.Text, want)
	}
	if len(c.Lists) != 1 {
		t.Fatalf("expected 1 ListSpan, got %+v", c.Lists)
	}
}

func TestBuildPass1EmptyWithLeadingNewlineReturnsNoOps(t *testing.T) {
	empty := CompileMarkdown("   \n\t\n")
	reqs, n := BuildPass1Requests(empty, 12, BuildOpts{TabID: "t.0", LeadingNewline: true})
	if len(reqs) != 0 || n != 0 {
		t.Fatalf("empty BuildPass1Requests(LeadingNewline:true) = (%d reqs, %d len), want (0, 0)", len(reqs), n)
	}
}

func TestBuildPass1ClearBulletsAndBaselineTextStyleReset(t *testing.T) {
	compiled := CompileMarkdown("Plain **bold** text")
	reqs, _ := BuildPass1Requests(compiled, 10, BuildOpts{
		TabID:          "t.0",
		LeadingNewline: true,
		ClearBullets:   true,
	})
	var (
		delBulletIdx     = -1
		baselineResetIdx = -1
		boldStyleIdx     = -1
	)
	for i, r := range reqs {
		if r.DeleteParagraphBullets != nil {
			delBulletIdx = i
			rng := r.DeleteParagraphBullets.Range
			if rng.StartIndex != 11 || rng.EndIndex != 11+compiled.UTF16Length+1 {
				t.Fatalf("DeleteParagraphBullets range = [%d, %d), want [11, %d)", rng.StartIndex, rng.EndIndex, 11+compiled.UTF16Length+1)
			}
		}
		if r.UpdateTextStyle != nil {
			if r.UpdateTextStyle.TextStyle != nil && !r.UpdateTextStyle.TextStyle.Bold &&
				r.UpdateTextStyle.Range.StartIndex == 11 &&
				r.UpdateTextStyle.Range.EndIndex == 11+compiled.UTF16Length {
				baselineResetIdx = i
			}
			if r.UpdateTextStyle.TextStyle != nil && r.UpdateTextStyle.TextStyle.Bold {
				boldStyleIdx = i
			}
		}
	}
	if delBulletIdx <= 0 {
		t.Fatalf("expected DeleteParagraphBullets after InsertText, reqs=%+v", reqs)
	}
	if baselineResetIdx < 0 || boldStyleIdx < 0 || baselineResetIdx >= boldStyleIdx {
		t.Fatalf("expected baseline UpdateTextStyle reset (%d) before bold span (%d)", baselineResetIdx, boldStyleIdx)
	}
}

func TestBuildPass1StyleResetsIncludeIndentFirstLineAndUnderline(t *testing.T) {
	compiled := CompileMarkdown("Hello")
	reqs, _ := BuildPass1Requests(compiled, 1, BuildOpts{TabID: "t.0"})

	var sawParaIndentFirstLine, sawTextUnderline bool
	for _, r := range reqs {
		if r.UpdateParagraphStyle != nil && containsCSVField(r.UpdateParagraphStyle.Fields, "indentFirstLine") {
			sawParaIndentFirstLine = true
		}
		if r.UpdateTextStyle != nil && containsCSVField(r.UpdateTextStyle.Fields, "underline") {
			sawTextUnderline = true
		}
	}
	if !sawParaIndentFirstLine {
		t.Fatalf("expected UpdateParagraphStyle reset mask to include indentFirstLine")
	}
	if !sawTextUnderline {
		t.Fatalf("expected baseline UpdateTextStyle reset mask to include underline")
	}
}

func TestMarkdownBRSoftBreakOutsideTableAndNewlineInsideTable(t *testing.T) {
	// Outside tables: <br> must emit vertical tab ("\v"), not hard paragraph break "\n".
	docMD := "# Title<br>Sub\n\n- Parent\n  - Line 1<br>Line 2\n\nPara 1<br/>Para 2\n"
	c := CompileMarkdown(docMD)
	want := "Title\vSub\nParent\n\tLine 1\vLine 2\nPara 1\vPara 2"
	if c.Text != want {
		t.Fatalf("outside-table <br> Text = %q, want %q", c.Text, want)
	}
	if len(c.ParagraphStyles) != 4 {
		t.Fatalf("expected 4 paragraphs (heading, 2 list items, 1 para), got %d: %+v", len(c.ParagraphStyles), c.ParagraphStyles)
	}

	// Inside table cells: <br> must still emit "\n".
	tblMD := "| H |\n| - |\n| A<br>B |\n"
	tc := CompileMarkdown(tblMD)
	if len(tc.Tables) != 1 || tc.Tables[0].Cells[1][0].Text != "A\nB" {
		t.Fatalf("table cell <br> text = %+v, want A\\nB", tc.Tables)
	}
}

func TestCompileMarkdownDeepNestedListClampsTabsToDocsLimit(t *testing.T) {
	var b strings.Builder
	for i := range 11 {
		b.WriteString(strings.Repeat("  ", i))
		b.WriteString("- item\n")
	}
	b.WriteString("\n| A |\n| - |\n| 1 |\n")
	c := CompileMarkdown(b.String())

	// Depths 0..10 clamped to max 8 leading tabs: 0+1+2+3+4+5+6+7+8+8+8 = 52.
	if len(c.Lists) != 1 {
		t.Fatalf("expected 1 list, got %d", len(c.Lists))
	}
	if c.Lists[0].RemovedTabs != 52 {
		t.Fatalf("RemovedTabs = %d, want 52 (clamped at 8 per item)", c.Lists[0].RemovedTabs)
	}
	if strings.Contains(c.Text, strings.Repeat("\t", 9)) {
		t.Fatalf("expected no item to have >8 leading tabs, got %q", c.Text)
	}
}
