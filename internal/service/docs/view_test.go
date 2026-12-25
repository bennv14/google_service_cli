package docs

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bennv14/google_service_cli/internal/output"
)

func TestDocumentMetaViews(t *testing.T) {
	meta := DocumentMeta{
		DocumentID: "doc-123",
		Title:      "Design Doc",
		URL:        docURL("doc-123"),
		RevisionID: "rev-1",
	}

	if meta.URL != "https://docs.google.com/document/d/doc-123/edit" {
		t.Fatalf("unexpected URL: %q", meta.URL)
	}

	headers := meta.Headers()
	if len(headers) != 4 || headers[0] != "DOCUMENT_ID" || headers[1] != "TITLE" || headers[2] != "URL" || headers[3] != "REVISION_ID" {
		t.Fatalf("unexpected headers: %v", headers)
	}
	rows := meta.Rows()
	if len(rows) != 1 || rows[0][0] != "doc-123" || rows[0][1] != "Design Doc" || rows[0][3] != "rev-1" {
		t.Fatalf("unexpected rows: %v", rows)
	}

	var buf bytes.Buffer
	if err := output.NewWriter("text", &buf).Render(meta); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Design Doc") || !strings.Contains(buf.String(), "rev-1") {
		t.Fatalf("unexpected text output: %q", buf.String())
	}

	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"documentId":"doc-123"`) || !strings.Contains(string(raw), `"revisionId":"rev-1"`) {
		t.Fatalf("unexpected json: %s", string(raw))
	}
}

func TestDocumentInfoViews(t *testing.T) {
	info := DocumentInfo{
		DocumentID: "doc-456",
		Title:      "Engineering Spec",
		URL:        docURL("doc-456"),
		RevisionID: "rev-9",
		Tabs: []TabSummary{
			{TabID: "t.0", Title: "Overview", Index: 0, NestingLevel: 0},
			{TabID: "t.1", Title: "Deep Dive", Index: 0, NestingLevel: 1, ParentTabID: "t.0"},
		},
	}

	headers := info.Headers()
	wantHeaders := []string{"TAB_ID", "TITLE", "LEVEL", "INDEX"}
	if strings.Join(headers, ",") != strings.Join(wantHeaders, ",") {
		t.Fatalf("headers = %v, want %v", headers, wantHeaders)
	}
	rows := info.Rows()
	if len(rows) != 2 || rows[0][0] != "t.0" || rows[1][0] != "t.1" || rows[1][2] != "1" {
		t.Fatalf("unexpected rows: %v", rows)
	}

	var buf bytes.Buffer
	if err := output.NewWriter("text", &buf).Render(info); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"Engineering Spec", "doc-456", "rev-9", "Overview", "  - Deep Dive"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output missing %q:\n%s", want, out)
		}
	}
}

func TestSectionListViews(t *testing.T) {
	list := SectionList{
		DocumentID: "doc-1",
		TabID:      "t.0",
		Sections: []SectionInfo{
			{
				Index:             1,
				Level:             2,
				Title:             "Data Flow",
				Path:              "Architecture > Data Flow",
				HeadingStartIndex: 120,
				HeadingEndIndex:   131,
				BodyStartIndex:    131,
				EndIndex:          485,
			},
		},
	}

	headers := list.Headers()
	wantHeaders := []string{"INDEX", "LEVEL", "TITLE", "PATH", "RANGE"}
	if strings.Join(headers, ",") != strings.Join(wantHeaders, ",") {
		t.Fatalf("headers = %v, want %v", headers, wantHeaders)
	}
	rows := list.Rows()
	if len(rows) != 1 || rows[0][0] != "1" || rows[0][1] != "H2" || rows[0][2] != "Data Flow" || rows[0][3] != "Architecture > Data Flow" || rows[0][4] != "120..485" {
		t.Fatalf("unexpected rows: %v", rows)
	}

	var buf bytes.Buffer
	if err := output.NewWriter("text", &buf).Render(list); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "H2 Data Flow (120..485)") {
		t.Fatalf("unexpected section text: %q", buf.String())
	}
}

func TestDocumentContentViews(t *testing.T) {
	content := DocumentContent{
		DocumentID:       "doc-1",
		Title:            "Spec",
		RevisionID:       "rev-2",
		Tab:              TabSummary{TabID: "t.0", Title: "Main"},
		Format:           "markdown",
		Markdown:         "# Hello\n\nWorld",
		PlainText:        "Hello\n\nWorld",
		Headings:         []SectionInfo{{Index: 1, Level: 1, Title: "Hello", Path: "Hello"}},
		NonMarkdownCount: 2,
	}

	var buf bytes.Buffer
	if err := output.NewWriter("text", &buf).Render(content); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "# Hello\n\nWorld\n" {
		t.Fatalf("markdown text view = %q, want %q", buf.String(), "# Hello\n\nWorld\n")
	}

	content.Format = "text"
	buf.Reset()
	if err := output.NewWriter("text", &buf).Render(content); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "Hello\n\nWorld\n" {
		t.Fatalf("plain text view = %q, want %q", buf.String(), "Hello\n\nWorld\n")
	}

	buf.Reset()
	if err := output.NewWriter("table", &buf).Render(content); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "DOCUMENT_ID") || !strings.Contains(buf.String(), "NON_MARKDOWN") {
		t.Fatalf("table view missing columns:\n%s", buf.String())
	}
}

func TestWriteAndReplaceResultViews(t *testing.T) {
	wr := WriteResult{
		DocumentID:     "doc-1",
		TabID:          "t.0",
		Section:        "Architecture > Data Flow",
		Action:         "section_replaced",
		RevisionID:     "rev-5",
		InsertedLength: 42,
	}

	var buf bytes.Buffer
	if err := output.NewWriter("table", &buf).Render(wr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "SECTION") || !strings.Contains(buf.String(), "section_replaced") {
		t.Fatalf("unexpected write table:\n%s", buf.String())
	}

	buf.Reset()
	if err := output.NewWriter("text", &buf).Render(wr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "section_replaced") || !strings.Contains(buf.String(), "42") {
		t.Fatalf("unexpected write text: %q", buf.String())
	}

	rr := ReplaceResult{
		DocumentID:         "doc-1",
		TabID:              "t.0",
		Find:               "v1",
		Replace:            "v2",
		OccurrencesChanged: 3,
		RevisionID:         "rev-6",
	}
	buf.Reset()
	if err := output.NewWriter("table", &buf).Render(rr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "OCCURRENCES_CHANGED") || !strings.Contains(buf.String(), "3") {
		t.Fatalf("unexpected replace table:\n%s", buf.String())
	}
	buf.Reset()
	if err := output.NewWriter("text", &buf).Render(rr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "3") || !strings.Contains(buf.String(), "doc-1") {
		t.Fatalf("unexpected replace text: %q", buf.String())
	}
}
