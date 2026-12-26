// internal/service/docs/ref_test.go
package docs

import (
	"strings"
	"testing"

	docsapi "google.golang.org/api/docs/v1"
)

func TestParseDocRef(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantID  string
		wantTab string
		wantErr bool
	}{
		{
			name:   "raw id",
			raw:    "1AbCdEfGhIjKlMnOpQrStUvWxYz_0123-45",
			wantID: "1AbCdEfGhIjKlMnOpQrStUvWxYz_0123-45",
		},
		{
			name:   "standard edit url",
			raw:    "https://docs.google.com/document/d/1AbC-def_123/edit",
			wantID: "1AbC-def_123",
		},
		{
			name:    "url with tab query and heading fragment",
			raw:     "https://docs.google.com/document/d/1AbC-def_123/edit?tab=t.abc123#heading=h.xyz",
			wantID:  "1AbC-def_123",
			wantTab: "t.abc123",
		},
		{
			name:    "url with account index u/0",
			raw:     "https://docs.google.com/document/u/0/d/1AbC-def_123/edit?tab=t.0",
			wantID:  "1AbC-def_123",
			wantTab: "t.0",
		},
		{
			name:   "preview url",
			raw:    "https://docs.google.com/document/d/1AbC-def_123/preview",
			wantID: "1AbC-def_123",
		},
		{
			name:   "bare document path without trailing action",
			raw:    "https://docs.google.com/document/d/1AbC-def_123",
			wantID: "1AbC-def_123",
		},
		{
			name:    "wrong host",
			raw:     "https://drive.google.com/document/d/1AbC-def_123/edit",
			wantErr: true,
		},
		{
			name:    "spreadsheets url rejected",
			raw:     "https://docs.google.com/spreadsheets/d/1AbC-def_123/edit",
			wantErr: true,
		},
		{
			name:    "missing doc id in url",
			raw:     "https://docs.google.com/document/d/",
			wantErr: true,
		},
		{
			name:    "empty input",
			raw:     "   ",
			wantErr: true,
		},
		{
			name:    "raw id with forbidden slash",
			raw:     "bad/id",
			wantErr: true,
		},
		{
			name:    "raw id with space",
			raw:     "bad id",
			wantErr: true,
		},
		{
			name:    "raw id with query char",
			raw:     "bad?id=1",
			wantErr: true,
		},
		{
			name:    "dot raw id rejected",
			raw:     ".",
			wantErr: true,
		},
		{
			name:    "dot-dot raw id rejected",
			raw:     "..",
			wantErr: true,
		},
		{
			name:    "dot-dot in url path rejected",
			raw:     "https://docs.google.com/document/d/../edit",
			wantErr: true,
		},
		{
			name:    "ftp scheme rejected",
			raw:     "ftp://docs.google.com/document/d/1AbC/edit",
			wantErr: true,
		},
		{
			name:    "file scheme rejected",
			raw:     "file://docs.google.com/document/d/1AbC/edit",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDocRef(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseDocRef(%q) = %+v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDocRef(%q) unexpected error: %v", tc.raw, err)
			}
			if got.DocumentID != tc.wantID || got.TabID != tc.wantTab {
				t.Fatalf("ParseDocRef(%q) = %+v, want ID=%q Tab=%q", tc.raw, got, tc.wantID, tc.wantTab)
			}
		})
	}
}

func TestFlattenAndResolveTabs(t *testing.T) {
	doc := &docsapi.Document{
		DocumentId: "doc-1",
		Title:      "Multi-Tab Doc",
		Tabs: []*docsapi.Tab{
			{
				TabProperties: &docsapi.TabProperties{TabId: "t.0", Title: "Overview", Index: 0, NestingLevel: 0},
				DocumentTab:   &docsapi.DocumentTab{Body: &docsapi.Body{Content: []*docsapi.StructuralElement{{StartIndex: 1, EndIndex: 2}}}},
				ChildTabs: []*docsapi.Tab{
					{
						TabProperties: &docsapi.TabProperties{TabId: "t.child1", Title: "Notes", Index: 0, NestingLevel: 1, ParentTabId: "t.0"},
						DocumentTab:   &docsapi.DocumentTab{Body: &docsapi.Body{Content: []*docsapi.StructuralElement{{StartIndex: 1, EndIndex: 10}}}},
					},
				},
			},
			{
				TabProperties: &docsapi.TabProperties{TabId: "t.2", Title: "Notes", Index: 1, NestingLevel: 0},
				DocumentTab:   &docsapi.DocumentTab{Body: &docsapi.Body{Content: []*docsapi.StructuralElement{{StartIndex: 1, EndIndex: 5}}}},
			},
		},
	}

	flat := FlattenTabs(doc)
	if len(flat) != 3 {
		t.Fatalf("FlattenTabs len = %d, want 3", len(flat))
	}
	if flat[0].TabID != "t.0" || flat[1].TabID != "t.child1" || flat[2].TabID != "t.2" {
		t.Fatalf("unexpected pre-order tabs: %+v", flat)
	}

	// Default resolves first tab.
	tab, err := ResolveTab(doc, "", "")
	if err != nil || tab.TabID != "t.0" {
		t.Fatalf("default ResolveTab = %v, %v; want t.0", tab, err)
	}

	// URL tab ID resolves when --tab is empty.
	tab, err = ResolveTab(doc, "", "t.child1")
	if err != nil || tab.TabID != "t.child1" {
		t.Fatalf("url tab ResolveTab = %v, %v; want t.child1", tab, err)
	}

	// Explicit --tab overrides URL ?tab=.
	tab, err = ResolveTab(doc, "t.2", "t.child1")
	if err != nil || tab.TabID != "t.2" {
		t.Fatalf("explicit tab ResolveTab = %v, %v; want t.2", tab, err)
	}

	// Case-insensitive unique title match.
	tab, err = ResolveTab(doc, "overview", "")
	if err != nil || tab.TabID != "t.0" {
		t.Fatalf("title ResolveTab = %v, %v; want t.0", tab, err)
	}

	// Ambiguous title lists matching IDs.
	_, err = ResolveTab(doc, "notes", "")
	if err == nil || !strings.Contains(err.Error(), "t.child1") || !strings.Contains(err.Error(), "t.2") {
		t.Fatalf("expected ambiguity error listing tab IDs, got: %v", err)
	}

	// Missing tab lists available tabs.
	_, err = ResolveTab(doc, "missing", "")
	if err == nil || !strings.Contains(err.Error(), "Overview") || !strings.Contains(err.Error(), "t.0") {
		t.Fatalf("expected not-found error listing tabs, got: %v", err)
	}
}

func TestFlattenTabsLegacySingleBodyFallback(t *testing.T) {
	doc := &docsapi.Document{
		DocumentId: "legacy-1",
		Title:      "Legacy Doc",
		Body: &docsapi.Body{
			Content: []*docsapi.StructuralElement{
				{StartIndex: 1, EndIndex: 8, Paragraph: &docsapi.Paragraph{Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Hello!\n"}}}}},
			},
		},
	}

	tab, err := ResolveTab(doc, "", "")
	if err != nil {
		t.Fatalf("ResolveTab legacy error: %v", err)
	}
	if tab.Title != "Legacy Doc" || tab.BodyEndIndex() != 8 {
		t.Fatalf("unexpected legacy tab: %+v (end=%d)", tab, tab.BodyEndIndex())
	}
	if !needsLeadingNewline(tab.Body) {
		t.Fatal("expected needsLeadingNewline=true for non-empty final paragraph")
	}

	emptyBody := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			{StartIndex: 1, EndIndex: 2, Paragraph: &docsapi.Paragraph{Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "\n"}}}}},
		},
	}
	if needsLeadingNewline(emptyBody) {
		t.Fatal("expected needsLeadingNewline=false for empty trailing paragraph")
	}

	hrBody := &docsapi.Body{
		Content: []*docsapi.StructuralElement{
			{StartIndex: 1, EndIndex: 7, Paragraph: &docsapi.Paragraph{Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "Intro\n"}}}}},
			{
				StartIndex: 7, EndIndex: 8,
				Paragraph: &docsapi.Paragraph{
					ParagraphStyle: &docsapi.ParagraphStyle{
						NamedStyleType: "NORMAL_TEXT",
						BorderBottom:   &docsapi.ParagraphBorder{Width: &docsapi.Dimension{Magnitude: 1, Unit: "PT"}},
					},
					Elements: []*docsapi.ParagraphElement{{TextRun: &docsapi.TextRun{Content: "\n"}}},
				},
			},
		},
	}
	if !needsLeadingNewline(hrBody) {
		t.Fatal("expected needsLeadingNewline=true when final paragraph is a horizontal rule")
	}
}
