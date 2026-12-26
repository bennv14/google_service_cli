package docs

import (
	"encoding/json"
	"strings"
	"testing"

	docsapi "google.golang.org/api/docs/v1"
)

func makeHeadingElem(start, end int64, style, headingID, text string) *docsapi.StructuralElement {
	return &docsapi.StructuralElement{
		StartIndex: start,
		EndIndex:   end,
		Paragraph: &docsapi.Paragraph{
			ParagraphStyle: &docsapi.ParagraphStyle{
				NamedStyleType: style,
				HeadingId:      headingID,
			},
			Elements: []*docsapi.ParagraphElement{
				{StartIndex: start, EndIndex: end, TextRun: &docsapi.TextRun{Content: text}},
			},
		},
	}
}

func makeParaElem(start, end int64, text string) *docsapi.StructuralElement {
	return &docsapi.StructuralElement{
		StartIndex: start,
		EndIndex:   end,
		Paragraph: &docsapi.Paragraph{
			ParagraphStyle: &docsapi.ParagraphStyle{NamedStyleType: "NORMAL_TEXT"},
			Elements: []*docsapi.ParagraphElement{
				{StartIndex: start, EndIndex: end, TextRun: &docsapi.TextRun{Content: text}},
			},
		},
	}
}

func TestExtractSectionsNestedBounds(t *testing.T) {
	body := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			makeHeadingElem(1, 10, "TITLE", "", "Doc Title\n"),
			makeHeadingElem(10, 23, "HEADING_1", "h.1", "Architecture\n"),
			makeParaElem(23, 35, "Arch intro.\n"),
			makeHeadingElem(35, 45, "HEADING_2", "h.2", "Data Flow\n"),
			makeParaElem(45, 60, "Flow details.\n"),
			makeHeadingElem(60, 69, "HEADING_3", "h.3", "Ingestion\n"),
			makeParaElem(69, 80, "Ingest.\n"),
			makeHeadingElem(80, 88, "HEADING_2", "h.4", "Summary\n"),
			makeParaElem(88, 100, "Arch sum.\n"),
			makeHeadingElem(100, 111, "HEADING_1", "h.5", "Operations\n"),
			makeHeadingElem(111, 119, "HEADING_2", "h.6", "Summary\n"),
		},
	}

	secs := ExtractSections(body)
	if len(secs) != 6 {
		t.Fatalf("ExtractSections len = %d, want 6", len(secs))
	}

	if secs[0].Path != "Architecture" || secs[0].HeadingStartIndex != 10 || secs[0].BodyStartIndex != 23 || secs[0].EndIndex != 100 {
		t.Fatalf("sec[0] = %+v", secs[0])
	}
	if secs[1].Path != "Architecture > Data Flow" || secs[1].BodyStartIndex != 45 || secs[1].EndIndex != 80 {
		t.Fatalf("sec[1] = %+v", secs[1])
	}
	if secs[2].Path != "Architecture > Data Flow > Ingestion" || secs[2].BodyStartIndex != 69 || secs[2].EndIndex != 80 {
		t.Fatalf("sec[2] = %+v", secs[2])
	}
	if secs[3].Path != "Architecture > Summary" || secs[3].BodyStartIndex != 88 || secs[3].EndIndex != 100 {
		t.Fatalf("sec[3] = %+v", secs[3])
	}
	if secs[4].Path != "Operations" || secs[4].BodyStartIndex != 111 || secs[4].EndIndex != 118 {
		t.Fatalf("sec[4] = %+v", secs[4])
	}
	if secs[5].Path != "Operations > Summary" || secs[5].HeadingStartIndex != 111 || secs[5].HeadingEndIndex != 119 || secs[5].BodyStartIndex != 118 || secs[5].EndIndex != 118 {
		t.Fatalf("sec[5] = %+v", secs[5])
	}
}

func TestResolveSectionDisambiguation(t *testing.T) {
	secs := []SectionInfo{
		{Index: 1, Level: 1, Title: "Architecture", Path: "Architecture", HeadingStartIndex: 10, HeadingEndIndex: 23, BodyStartIndex: 23, EndIndex: 100},
		{Index: 2, Level: 2, Title: "Summary", Path: "Architecture > Summary", HeadingStartIndex: 80, HeadingEndIndex: 88, BodyStartIndex: 88, EndIndex: 100},
		{Index: 3, Level: 1, Title: "Operations", Path: "Operations", HeadingStartIndex: 100, HeadingEndIndex: 111, BodyStartIndex: 111, EndIndex: 140},
		{Index: 4, Level: 2, Title: "Summary", Path: "Operations > Summary", HeadingStartIndex: 111, HeadingEndIndex: 119, BodyStartIndex: 119, EndIndex: 140},
	}

	got, err := ResolveSection(secs, "architecture", 0)
	if err != nil || got.Index != 1 {
		t.Fatalf("unique match = %+v, %v", got, err)
	}

	got, err = ResolveSection(secs, "operations > summary", 0)
	if err != nil || got.Index != 4 {
		t.Fatalf("path match = %+v, %v", got, err)
	}

	_, err = ResolveSection(secs, "Summary", 0)
	if err == nil || !strings.Contains(err.Error(), "Architecture > Summary") || !strings.Contains(err.Error(), "Operations > Summary") {
		t.Fatalf("expected ambiguity error, got: %v", err)
	}

	got, err = ResolveSection(secs, "Summary", 2)
	if err != nil || got.Path != "Operations > Summary" {
		t.Fatalf("indexed match = %+v, %v", got, err)
	}

	if _, err := ResolveSection(secs, "Summary", 3); err == nil {
		t.Fatal("expected error for out-of-range --index")
	}

	_, err = ResolveSection(secs, "Missing", 0)
	if err == nil || !strings.Contains(err.Error(), "Architecture") {
		t.Fatalf("expected not-found error listing headings, got: %v", err)
	}

	rBody := sectionRange(got, false)
	if rBody.Start != 119 || rBody.End != 140 {
		t.Fatalf("body range = %+v, want {119 140}", rBody)
	}
	rFull := sectionRange(got, true)
	if rFull.Start != 111 || rFull.End != 140 {
		t.Fatalf("full range = %+v, want {111 140}", rFull)
	}
}

func TestExtractSectionsEmptyReturnsNonNilJSONArray(t *testing.T) {
	if got := ExtractSections(nil); got == nil || len(got) != 0 {
		t.Fatalf("ExtractSections(nil) = %#v, want non-nil empty slice", got)
	}
	body := &docsapi.Body{Content: []*docsapi.StructuralElement{makeParaElem(1, 6, "Text\n")}}
	secs := ExtractSections(body)
	if secs == nil || len(secs) != 0 {
		t.Fatalf("ExtractSections(no headings) = %#v, want non-nil empty slice", secs)
	}
	raw, err := json.Marshal(SectionList{DocumentID: "doc-1", TabID: "t.0", Sections: secs})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sections":[]`) {
		t.Fatalf("expected JSON empty array, got: %s", string(raw))
	}
}

func TestResolveSectionHeadingContainingAngleBracket(t *testing.T) {
	secs := []SectionInfo{
		{Index: 1, Level: 1, Title: "Root", Path: "Root", HeadingStartIndex: 1, HeadingEndIndex: 6, BodyStartIndex: 6, EndIndex: 40},
		{Index: 2, Level: 2, Title: "A > B", Path: "Root > A > B", HeadingStartIndex: 6, HeadingEndIndex: 12, BodyStartIndex: 12, EndIndex: 40},
	}
	got, err := ResolveSection(secs, "A > B", 0)
	if err != nil || got.Index != 2 {
		t.Fatalf("ResolveSection(%q) = (%+v, %v), want Index 2", "A > B", got, err)
	}
}

func TestSectionReadRangeTrailingElementsAndEmptyHeading(t *testing.T) {
	hrElem := &docsapi.StructuralElement{
		StartIndex: 7,
		EndIndex:   8,
		Paragraph: &docsapi.Paragraph{
			ParagraphStyle: &docsapi.ParagraphStyle{
				NamedStyleType: "NORMAL_TEXT",
				BorderBottom:   &docsapi.ParagraphBorder{Width: &docsapi.Dimension{Magnitude: 1, Unit: "PT"}},
			},
			Elements: []*docsapi.ParagraphElement{{StartIndex: 7, EndIndex: 8, TextRun: &docsapi.TextRun{Content: "\n"}}},
		},
	}
	bodyWithHR := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			makeHeadingElem(1, 7, "HEADING_1", "h.1", "Intro\n"),
			hrElem,
		},
	}
	secsHR := ExtractSections(bodyWithHR)
	bodyEndHR := bodyEndIndex(bodyWithHR)
	if got := sectionReadRange(secsHR, secsHR[0], bodyEndHR, false); got.Start != 7 || got.End != 8 {
		t.Fatalf("trailing HR read range = %+v, want {7 8}", got)
	}
	if got := sectionReadRange(secsHR, secsHR[0], bodyEndHR, true); got.Start != 1 || got.End != 8 {
		t.Fatalf("trailing HR includeHeading read range = %+v, want {1 8}", got)
	}

	// Heading that is literally the final paragraph: body read range must be empty (not leak heading).
	bodyOnlyHeading := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			makeHeadingElem(1, 7, "HEADING_1", "h.1", "Intro\n"),
		},
	}
	secsOnly := ExtractSections(bodyOnlyHeading)
	if got := sectionReadRange(secsOnly, secsOnly[0], bodyEndIndex(bodyOnlyHeading), false); got.Start != 7 || got.End != 7 {
		t.Fatalf("lone heading body read range = %+v, want {7 7}", got)
	}

	// Empty heading at [bodyLimit, bodyEnd) must NOT leak into the preceding section.
	bodyWithEmptyFinalHeading := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			makeHeadingElem(1, 7, "HEADING_1", "h.1", "Intro\n"),
			makeHeadingElem(7, 8, "HEADING_1", "h.2", "\n"),
		},
	}
	secsEmpty := ExtractSections(bodyWithEmptyFinalHeading)
	if sectionReachesTabEnd(secsEmpty, secsEmpty[0]) {
		t.Fatalf("sec[0] must not reach tab end when followed by an empty heading at bodyLimit")
	}
	if got := sectionReadRange(secsEmpty, secsEmpty[0], bodyEndIndex(bodyWithEmptyFinalHeading), false); got.Start != 7 || got.End != 7 {
		t.Fatalf("sec[0] before empty heading read range = %+v, want {7 7}", got)
	}
	if !sectionReachesTabEnd(secsEmpty, secsEmpty[1]) {
		t.Fatalf("sec[1] (empty final heading) should reach tab end")
	}
}
