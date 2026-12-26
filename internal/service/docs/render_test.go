package docs

import (
	"strings"
	"testing"

	docsapi "google.golang.org/api/docs/v1"
)

func TestRenderTabGoldenMarkdownAndPlainText(t *testing.T) {
	tab := &ResolvedTab{
		TabID: "t.0",
		Title: "Main",
		Lists: map[string]docsapi.List{
			"list-u": {
				ListProperties: &docsapi.ListProperties{
					NestingLevels: []*docsapi.NestingLevel{
						{GlyphSymbol: "●"},
						{GlyphSymbol: "○"},
					},
				},
			},
			"list-o": {
				ListProperties: &docsapi.ListProperties{
					NestingLevels: []*docsapi.NestingLevel{
						{GlyphType: "DECIMAL"},
						{GlyphType: "ALPHA"},
					},
				},
			},
		},
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				// Heading 1 with Vietnamese + emoji
				{
					StartIndex: 1, EndIndex: 20,
					Paragraph: &docsapi.Paragraph{
						ParagraphStyle: &docsapi.ParagraphStyle{NamedStyleType: "HEADING_1"},
						Elements: []*docsapi.ParagraphElement{
							{TextRun: &docsapi.TextRun{Content: "Xin chào 🚀\n"}},
						},
					},
				},
				// Inline styles: bold with outer whitespace normalization, italic, strike, code with backtick, link
				{
					StartIndex: 20, EndIndex: 100,
					Paragraph: &docsapi.Paragraph{
						ParagraphStyle: &docsapi.ParagraphStyle{NamedStyleType: "NORMAL_TEXT"},
						Elements: []*docsapi.ParagraphElement{
							{TextRun: &docsapi.TextRun{Content: "See"}},
							{TextRun: &docsapi.TextRun{Content: " bold ", TextStyle: &docsapi.TextStyle{Bold: true}}},
							{TextRun: &docsapi.TextRun{Content: "and "}},
							{TextRun: &docsapi.TextRun{Content: "italic", TextStyle: &docsapi.TextStyle{Italic: true}}},
							{TextRun: &docsapi.TextRun{Content: ", "}},
							{TextRun: &docsapi.TextRun{Content: "old", TextStyle: &docsapi.TextStyle{Strikethrough: true}}},
							{TextRun: &docsapi.TextRun{Content: ", "}},
							{TextRun: &docsapi.TextRun{Content: "a`b", TextStyle: &docsapi.TextStyle{WeightedFontFamily: &docsapi.WeightedFontFamily{FontFamily: "Roboto Mono"}}}},
							{TextRun: &docsapi.TextRun{Content: ", "}},
							{TextRun: &docsapi.TextRun{Content: "docs", TextStyle: &docsapi.TextStyle{Bold: true, Link: &docsapi.Link{Url: "https://example.com"}}}},
							{TextRun: &docsapi.TextRun{Content: "\n"}},
						},
					},
				},
				// Nested unordered list
				{
					StartIndex: 100, EndIndex: 110,
					Paragraph: &docsapi.Paragraph{
						Bullet:   &docsapi.Bullet{ListId: "list-u", NestingLevel: 0},
						Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Top\n"}}},
					},
				},
				{
					StartIndex: 110, EndIndex: 120,
					Paragraph: &docsapi.Paragraph{
						Bullet:   &docsapi.Bullet{ListId: "list-u", NestingLevel: 1},
						Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Child\n"}}},
					},
				},
				// Ordered list
				{
					StartIndex: 120, EndIndex: 130,
					Paragraph: &docsapi.Paragraph{
						Bullet:   &docsapi.Bullet{ListId: "list-o", NestingLevel: 0},
						Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Step one\n"}}},
					},
				},
				// Horizontal rule via BorderBottom on empty paragraph
				{
					StartIndex: 130, EndIndex: 131,
					Paragraph: &docsapi.Paragraph{
						ParagraphStyle: &docsapi.ParagraphStyle{
							BorderBottom: &docsapi.ParagraphBorder{Width: &docsapi.Dimension{Magnitude: 1, Unit: "PT"}},
						},
						Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "\n"}}},
					},
				},
				// GFM Table with pipe escaping & multi-line cell
				{
					StartIndex: 131, EndIndex: 200,
					Table: &docsapi.Table{
						Rows: 2, Columns: 2,
						TableRows: []*docsapi.TableRow{
							{
								TableCells: []*docsapi.TableCell{
									{Content: []*docsapi.StructuralElement{makeParaElem(133, 138, "Key\n")}},
									{Content: []*docsapi.StructuralElement{makeParaElem(139, 145, "Val|2\n")}},
								},
							},
							{
								TableCells: []*docsapi.TableCell{
									{Content: []*docsapi.StructuralElement{makeParaElem(147, 150, "a\n"), makeParaElem(150, 153, "b\n")}},
									{Content: []*docsapi.StructuralElement{makeParaElem(154, 158, "ok\n")}},
								},
							},
						},
					},
				},
			},
		},
	}

	res := RenderTab(tab)
	if res.NonMarkdown.Total != 0 {
		t.Fatalf("NonMarkdown.Total = %d, want 0", res.NonMarkdown.Total)
	}

	wantSubstrings := []string{
		"# Xin chào 🚀",
		"See **bold** and *italic*, ~~old~~, ``a`b``, [**docs**](https://example.com)",
		"- Top\n  - Child",
		"1. Step one",
		"\n---\n",
		"| Key | Val\\|2 |\n| --- | --- |\n| a<br>b | ok |",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("Markdown missing %q:\n---\n%s\n---", want, res.Markdown)
		}
	}

	// Plain text has no Markdown syntax markers.
	if strings.Contains(res.Text, "**bold**") || strings.Contains(res.Text, "# Xin chào") {
		t.Fatalf("Plain text unexpectedly contains Markdown markers:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "Xin chào 🚀") || !strings.Contains(res.Text, "See bold and italic") {
		t.Fatalf("Plain text missing expected content:\n%s", res.Text)
	}
}

func TestRenderRangeNonMarkdownScoping(t *testing.T) {
	tab := &ResolvedTab{
		TabID: "t.0",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				makeHeadingElem(1, 10, "HEADING_1", "h.1", "Intro\n"),
				{
					StartIndex: 10, EndIndex: 20,
					Paragraph: &docsapi.Paragraph{
						PositionedObjectIds: []string{"pos-1"},
						Elements: []*docsapi.ParagraphElement{
							{InlineObjectElement: &docsapi.InlineObjectElement{InlineObjectId: "img-1"}},
							{FootnoteReference: &docsapi.FootnoteReference{FootnoteNumber: "1"}},
							{TextRun: &docsapi.TextRun{Content: "\n"}},
						},
					},
				},
				makeHeadingElem(20, 30, "HEADING_1", "h.2", "Clean\n"),
				makeParaElem(30, 40, "Just text\n"),
			},
		},
	}

	full := RenderTab(tab)
	if full.NonMarkdown.Total != 3 {
		t.Fatalf("full NonMarkdown.Total = %d, want 3 (%v)", full.NonMarkdown.Total, full.NonMarkdown.Counts)
	}
	if !strings.Contains(full.Markdown, "![image](inline-object:img-1)") || !strings.Contains(full.Markdown, "[footnote]") {
		t.Fatalf("full Markdown missing placeholders:\n%s", full.Markdown)
	}

	// Range covering only "Clean" section body [30, 39) has zero non-Markdown elements.
	cleanOnly := RenderRange(tab, &IndexRange{Start: 30, End: 39})
	if cleanOnly.NonMarkdown.Total != 0 {
		t.Fatalf("clean section NonMarkdown.Total = %d, want 0", cleanOnly.NonMarkdown.Total)
	}
	if cleanOnly.Markdown != "Just text" {
		t.Fatalf("clean section Markdown = %q, want %q", cleanOnly.Markdown, "Just text")
	}

	// Empty range yields empty result.
	empty := RenderRange(tab, &IndexRange{Start: 30, End: 30})
	if empty.Markdown != "" || empty.Text != "" || empty.NonMarkdown.Total != 0 {
		t.Fatalf("empty range result = %+v", empty)
	}

	// Verify remaining non-Markdown elements & native HorizontalRule / TITLE rendering.
	richTab := &ResolvedTab{
		TabID: "t.0",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				makeHeadingElem(1, 8, "TITLE", "", "My Doc\n"),
				{StartIndex: 8, EndIndex: 10, Paragraph: &docsapi.Paragraph{Elements: []*docsapi.ParagraphElement{{HorizontalRule: &docsapi.HorizontalRule{}}}}},
				{StartIndex: 10, EndIndex: 20, Paragraph: &docsapi.Paragraph{Elements: []*docsapi.ParagraphElement{
					{Equation: &docsapi.Equation{}},
					{Person: &docsapi.Person{PersonProperties: &docsapi.PersonProperties{Name: "Alice"}}},
					{RichLink: &docsapi.RichLink{RichLinkProperties: &docsapi.RichLinkProperties{Title: "Spec", Uri: "https://example.com"}}},
					{AutoText: &docsapi.AutoText{}},
					{TextRun: &docsapi.TextRun{Content: "\n"}},
				}}},
				{StartIndex: 20, EndIndex: 25, TableOfContents: &docsapi.TableOfContents{}},
			},
		},
	}
	richRes := RenderTab(richTab)
	if richRes.NonMarkdown.Total != 5 {
		t.Fatalf("richRes.NonMarkdown.Total = %d, want 5 (%v)", richRes.NonMarkdown.Total, richRes.NonMarkdown.Counts)
	}
	for _, want := range []string{"# My Doc", "---", "[equation]", "@Alice", "[Spec](https://example.com)", "[auto-text]", "[table of contents]"} {
		if !strings.Contains(richRes.Markdown, want) {
			t.Fatalf("rich Markdown missing %q:\n%s", want, richRes.Markdown)
		}
	}
}

func TestRenderEdgeCasesAndReportSummary(t *testing.T) {
	if res := RenderTab(nil); res.Markdown != "" || res.Text != "" || res.NonMarkdown.Summary() != "" {
		t.Fatalf("RenderTab(nil) = %+v", res)
	}

	tab := &ResolvedTab{
		TabID: "t.0",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				{
					StartIndex: 1, EndIndex: 15,
					Paragraph: &docsapi.Paragraph{
						ParagraphStyle: &docsapi.ParagraphStyle{
							BorderLeft: &docsapi.ParagraphBorder{Width: &docsapi.Dimension{Magnitude: 3, Unit: "PT"}},
						},
						Elements: []*docsapi.ParagraphElement{
							{TextRun: &docsapi.TextRun{Content: "Line1\vLine2\n"}},
						},
					},
				},
				{
					StartIndex: 15, EndIndex: 30,
					Paragraph: &docsapi.Paragraph{
						Elements: []*docsapi.ParagraphElement{
							{Person: &docsapi.Person{PersonProperties: &docsapi.PersonProperties{Email: "bob@example.com"}}},
							{TextRun: &docsapi.TextRun{Content: " "}},
							{RichLink: &docsapi.RichLink{}},
							{TextRun: &docsapi.TextRun{Content: "\n"}},
						},
					},
				},
			},
		},
	}

	res := RenderTab(tab)
	if !strings.Contains(res.Markdown, "> Line1  \n> Line2") {
		t.Fatalf("expected blockquote with soft break and > prefix on continuation line, got:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Text, "Line1\nLine2") {
		t.Fatalf("expected plain text newline for \\v, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Markdown, "@bob@example.com [rich link]") {
		t.Fatalf("expected email fallback and rich link fallback, got:\n%s", res.Markdown)
	}
	wantSummary := "1 person chip, 1 rich link"
	if got := res.NonMarkdown.Summary(); got != wantSummary {
		t.Fatalf("Summary() = %q, want %q", got, wantSummary)
	}
}

func TestRenderTableOrderedListsAndNestedTables(t *testing.T) {
	tab := &ResolvedTab{
		TabID: "t.0",
		Lists: map[string]docsapi.List{
			"list-o": {
				ListProperties: &docsapi.ListProperties{
					NestingLevels: []*docsapi.NestingLevel{
						{GlyphType: "DECIMAL"},
					},
				},
			},
		},
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				{
					StartIndex: 1, EndIndex: 60,
					Table: &docsapi.Table{
						Rows: 1, Columns: 2,
						TableRows: []*docsapi.TableRow{
							{
								TableCells: []*docsapi.TableCell{
									{
										Content: []*docsapi.StructuralElement{
											{
												StartIndex: 3, EndIndex: 10,
												Paragraph: &docsapi.Paragraph{
													Bullet:   &docsapi.Bullet{ListId: "list-o", NestingLevel: 0},
													Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "First\n"}}},
												},
											},
											{
												StartIndex: 10, EndIndex: 18,
												Paragraph: &docsapi.Paragraph{
													Bullet:   &docsapi.Bullet{ListId: "list-o", NestingLevel: 0},
													Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Second\n"}}},
												},
											},
										},
									},
									{
										Content: []*docsapi.StructuralElement{
											{
												StartIndex: 20, EndIndex: 40,
												Table: &docsapi.Table{Rows: 1, Columns: 1},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	res := RenderTab(tab)
	if !strings.Contains(res.Markdown, "1. First<br>1. Second") {
		t.Fatalf("expected ordered list markers inside table cell, got:\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "- First") {
		t.Fatalf("expected ordered list not rendered as unordered bullet:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "[nested table]") || !strings.Contains(res.Text, "[nested table]") {
		t.Fatalf("expected [nested table] placeholder in markdown and text:\nmd=%q\ntxt=%q", res.Markdown, res.Text)
	}
	if res.NonMarkdown.Total != 1 || res.NonMarkdown.Counts["nested table"] != 1 {
		t.Fatalf("NonMarkdown = %+v, want Total=1 nested table=1", res.NonMarkdown)
	}
}

func TestRenderCodeBlockRoundTripWithIndentationAndBackticks(t *testing.T) {
	monoStyle := func() *docsapi.TextStyle {
		return &docsapi.TextStyle{
			WeightedFontFamily: &docsapi.WeightedFontFamily{FontFamily: "Roboto Mono"},
		}
	}
	codePara := func(start, end int64, line string) *docsapi.StructuralElement {
		return &docsapi.StructuralElement{
			StartIndex: start,
			EndIndex:   end,
			Paragraph: &docsapi.Paragraph{
				ParagraphStyle: &docsapi.ParagraphStyle{
					NamedStyleType: "NORMAL_TEXT",
					IndentStart:    &docsapi.Dimension{Magnitude: 18, Unit: "PT"},
				},
				Elements: []*docsapi.ParagraphElement{
					{TextRun: &docsapi.TextRun{Content: line, TextStyle: monoStyle()}},
				},
			},
		}
	}

	tab := &ResolvedTab{
		TabID: "t.0",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				makeParaElem(1, 7, "Intro\n"),
				codePara(7, 21, "func main() {\n"),
				codePara(21, 43, "    fmt.Println(\"hi\")\n"),
				codePara(43, 44, "\n"),
				codePara(44, 59, "    // ```tick\n"),
				codePara(59, 61, "}\n"),
				makeParaElem(61, 67, "Outro\n"),
			},
		},
	}

	res := RenderTab(tab)
	wantMD := "Intro\n\n````\nfunc main() {\n    fmt.Println(\"hi\")\n\n    // ```tick\n}\n````\n\nOutro"
	if res.Markdown != wantMD {
		t.Fatalf("code block Markdown mismatch:\ngot:\n%s\nwant:\n%s", res.Markdown, wantMD)
	}
	wantTxt := "Intro\n\nfunc main() {\n    fmt.Println(\"hi\")\n\n    // ```tick\n}\n\nOutro"
	if res.Text != wantTxt {
		t.Fatalf("code block PlainText mismatch:\ngot:\n%s\nwant:\n%s", res.Text, wantTxt)
	}

	// Round-trip back through CompileMarkdown must preserve exact indented code without literal backticks.
	compiled := CompileMarkdown(res.Markdown)
	wantCompiled := "Intro\nfunc main() {\n    fmt.Println(\"hi\")\n\n    // ```tick\n}\nOutro"
	if compiled.Text != wantCompiled {
		t.Fatalf("round-trip compiled.Text mismatch:\ngot:  %q\nwant: %q", compiled.Text, wantCompiled)
	}
}
