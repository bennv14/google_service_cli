// internal/service/docs/docs_test.go
package docs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/api/option"
)

func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	cl, err := NewClient(context.Background(), srv.Client(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return cl
}

func sampleDocJSON(docID, revID string) map[string]any {
	return map[string]any{
		"documentId": docID,
		"title":      "Spec Doc",
		"revisionId": revID,
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main", "index": 0},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1", "headingId": "h.1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 13,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"startIndex": 7, "endIndex": 13, "textRun": map[string]any{"content": "Hello\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestClientCreateInfoReadAppendReplaceClear(t *testing.T) {
	var lastBatch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-new",
				"title":      "New Doc",
				"revisionId": "rev-1",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-1":
			if r.URL.Query().Get("includeTabsContent") != "true" {
				http.Error(w, "missing includeTabsContent=true", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-1", "rev-2"))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			_ = json.NewDecoder(r.Body).Decode(&lastBatch)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-1",
				"writeControl": map[string]any{"requiredRevisionId": "rev-3"},
				"replies": []map[string]any{
					{"replaceAllText": map[string]any{"occurrencesChanged": 2}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	// Create with initial Markdown.
	meta, err := cl.Create(ctx, "New Doc", "# Hello", false)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if meta.DocumentID != "doc-new" || meta.RevisionID != "rev-3" {
		t.Fatalf("Create meta = %+v", meta)
	}

	// Info.
	info, err := cl.Info(ctx, "doc-1")
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Title != "Spec Doc" || len(info.Tabs) != 1 || info.Tabs[0].TabID != "t.0" {
		t.Fatalf("Info = %+v", info)
	}

	// Read full tab and section.
	content, err := cl.Read(ctx, "doc-1", "", "", "markdown", "Intro", 0, false)
	if err != nil {
		t.Fatalf("Read section: %v", err)
	}
	if content.Markdown != "Hello" || content.PlainText != "Hello" || content.Section == nil || content.Section.Title != "Intro" {
		t.Fatalf("Read section = %+v", content)
	}

	// ListSections.
	secList, err := cl.ListSections(ctx, "doc-1", "", "")
	if err != nil {
		t.Fatalf("ListSections: %v", err)
	}
	if len(secList.Sections) != 1 || secList.Sections[0].Title != "Intro" {
		t.Fatalf("ListSections = %+v", secList)
	}

	// Append inserts at bodyEndIndex - 1 (12) with leading newline.
	wr, err := cl.Append(ctx, "doc-1", "", "", "World", false)
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if wr.Action != "appended" || wr.RevisionID != "rev-3" {
		t.Fatalf("Append result = %+v", wr)
	}
	reqs := lastBatch["requests"].([]any)
	ins := reqs[0].(map[string]any)["insertText"].(map[string]any)
	if ins["text"].(string) != "\nWorld" || int64(ins["location"].(map[string]any)["index"].(float64)) != 12 {
		t.Fatalf("unexpected append InsertText: %+v", ins)
	}

	// Replace across all tabs omits tabsCriteria.
	rr, err := cl.Replace(ctx, "doc-1", "", "", "Hello", "Hi", true)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if rr.OccurrencesChanged != 2 {
		t.Fatalf("Replace occurrences = %d, want 2", rr.OccurrencesChanged)
	}
	repReq := lastBatch["requests"].([]any)[0].(map[string]any)["replaceAllText"].(map[string]any)
	if _, hasTabs := repReq["tabsCriteria"]; hasTabs {
		t.Fatalf("expected tabsCriteria omitted when no tab specified: %+v", repReq)
	}

	// Replace with --tab sets tabsCriteria.tabIds.
	rrTab, err := cl.Replace(ctx, "doc-1", "Main", "", "Hello", "Hi", false)
	if err != nil || rrTab.TabID != "t.0" {
		t.Fatalf("Replace with tab = %+v, %v", rrTab, err)
	}
	repTabReq := lastBatch["requests"].([]any)[0].(map[string]any)["replaceAllText"].(map[string]any)
	tcMap := repTabReq["tabsCriteria"].(map[string]any)
	if tcMap["tabIds"].([]any)[0].(string) != "t.0" {
		t.Fatalf("expected tabsCriteria.tabIds=[t.0], got %+v", tcMap)
	}

	// Insert at start appends separating newline on non-empty tab; out-of-range index fails.
	insRes, err := cl.Insert(ctx, "doc-1", "", "", "start", "Top", false)
	if err != nil || insRes.Action != "inserted" {
		t.Fatalf("Insert start = %+v, %v", insRes, err)
	}
	insStartReq := lastBatch["requests"].([]any)[0].(map[string]any)["insertText"].(map[string]any)
	if insStartReq["text"].(string) != "Top\n" || int64(insStartReq["location"].(map[string]any)["index"].(float64)) != 1 {
		t.Fatalf("unexpected insert start request: %+v", insStartReq)
	}
	if _, err := cl.Insert(ctx, "doc-1", "", "", "999", "Bad", false); err == nil {
		t.Fatal("expected out-of-range index error")
	}

	// Section replace & section append.
	secRep, err := cl.ReplaceSection(ctx, "doc-1", "", "", "Intro", 0, false, "Replaced body", false, "", false)
	if err != nil || secRep.Action != "section_replaced" || secRep.Section != "Intro" {
		t.Fatalf("ReplaceSection = %+v, %v", secRep, err)
	}
	secApp, err := cl.AppendSection(ctx, "doc-1", "", "", "Intro", 0, "Tail", false)
	if err != nil || secApp.Action != "section_appended" {
		t.Fatalf("AppendSection = %+v, %v", secApp, err)
	}

	// Clear sends DeleteContentRange [1, 12) + UpdateParagraphStyle NORMAL_TEXT + WriteControl when revision provided.
	clr, err := cl.Clear(ctx, "doc-1", "", "", "rev-2")
	if err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if clr.Action != "cleared" {
		t.Fatalf("Clear = %+v", clr)
	}
	wc := lastBatch["writeControl"].(map[string]any)
	if wc["requiredRevisionId"] != "rev-2" {
		t.Fatalf("expected requiredRevisionId=rev-2, got %+v", wc)
	}
	clrReqs := lastBatch["requests"].([]any)
	if len(clrReqs) < 2 {
		t.Fatalf("expected at least 2 clear requests, got %d", len(clrReqs))
	}
	delRange := clrReqs[0].(map[string]any)["deleteContentRange"].(map[string]any)["range"].(map[string]any)
	if int64(delRange["startIndex"].(float64)) != 1 || int64(delRange["endIndex"].(float64)) != 12 {
		t.Fatalf("unexpected DeleteContentRange: %+v", delRange)
	}
}

func TestClientTwoPassTableWriteAndNonMarkdownGuard(t *testing.T) {
	batchCalls := 0
	getCalls := 0
	var pass2WriteControl map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-tbl":
			getCalls++
			if getCalls == 1 {
				_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-tbl", "rev-10"))
				return
			}
			// Post-Pass-1 snapshot containing newly inserted 2x2 table.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-tbl",
				"revisionId": "rev-11",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 40,
										"table": map[string]any{
											"rows": 2, "columns": 2,
											"tableRows": []map[string]any{
												{"tableCells": []map[string]any{
													{"startIndex": 3, "content": []map[string]any{{"startIndex": 4, "endIndex": 5}}},
													{"startIndex": 6, "content": []map[string]any{{"startIndex": 7, "endIndex": 8}}},
												}},
												{"tableCells": []map[string]any{
													{"startIndex": 10, "content": []map[string]any{{"startIndex": 11, "endIndex": 12}}},
													{"startIndex": 13, "content": []map[string]any{{"startIndex": 14, "endIndex": 15}}},
												}},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-img":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-img",
				"revisionId": "rev-1",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 5,
										"paragraph": map[string]any{
											"elements": []map[string]any{
												{"inlineObjectElement": map[string]any{"inlineObjectId": "img-1"}},
												{"textRun": map[string]any{"content": "\n"}},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			batchCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if batchCalls == 2 {
				pass2WriteControl, _ = body["writeControl"].(map[string]any)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"documentId":   "doc-tbl",
					"writeControl": map[string]any{"requiredRevisionId": "rev-12"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-tbl",
				"writeControl": map[string]any{"requiredRevisionId": "rev-11"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	// 2-pass table write executes 2 batchUpdates and passes Pass 1's revision into Pass 2.
	res, err := cl.Update(ctx, "doc-tbl", "", "", "| A | B |\n| --- | --- |\n| 1 | 2 |", false, "", false)
	if err != nil {
		t.Fatalf("Update with table: %v", err)
	}
	if batchCalls != 2 || res.RevisionID != "rev-12" {
		t.Fatalf("batchCalls=%d res=%+v, want 2 calls and rev-12", batchCalls, res)
	}
	if pass2WriteControl == nil || pass2WriteControl["requiredRevisionId"] != "rev-11" {
		t.Fatalf("Pass 2 missing RequiredRevisionId rev-11: %+v", pass2WriteControl)
	}

	// Non-Markdown guard blocks Update without --force.
	_, err = cl.Update(ctx, "doc-img", "", "", "new text", false, "", false)
	if guardErr, ok := errors.AsType[*NonMarkdownGuardError](err); !ok || guardErr.Report.Total != 1 {
		t.Fatalf("expected NonMarkdownGuardError with Total=1, got %v", err)
	}

	// --force bypasses NonMarkdownGuardError and omits WriteControl.
	forceRes, err := cl.Update(ctx, "doc-img", "", "", "new text", false, "", true)
	if err != nil || forceRes.Action != "updated" {
		t.Fatalf("Update with --force = %+v, %v", forceRes, err)
	}

	// Combining --revision and --force returns validation error.
	if _, err := cl.Update(ctx, "doc-img", "", "", "new", false, "rev-1", true); err == nil {
		t.Fatal("expected error when combining --revision and --force")
	}
}

type failingReadCloser struct {
	chunk []byte
	read  bool
}

func (f *failingReadCloser) Read(p []byte) (int, error) {
	if !f.read {
		f.read = true
		n := copy(p, f.chunk)
		return n, nil
	}
	return 0, errors.New("stream broken mid-flight")
}
func (f *failingReadCloser) Close() error { return nil }

type mockExporter struct {
	rc  io.ReadCloser
	err error
}

func (m mockExporter) Export(ctx context.Context, docID, mimeType string) (io.ReadCloser, error) {
	return m.rc, m.err
}

func TestDriveExportAndPartialFileCleanup(t *testing.T) {
	var gotMime string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/files/doc-exp/export") {
			gotMime = r.URL.Query().Get("mimeType")
			_, _ = w.Write([]byte("# Exported MD\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	exp, err := NewDriveExporter(context.Background(), srv.Client(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewDriveExporter: %v", err)
	}

	// Infer format from .md extension and write to file.
	outPath := filepath.Join(t.TempDir(), "report.md")
	fmtUsed, err := ExportDocument(context.Background(), exp, "doc-exp", "", outPath, nil, false)
	if err != nil {
		t.Fatalf("ExportDocument: %v", err)
	}
	if fmtUsed != "md" || gotMime != "text/markdown" {
		t.Fatalf("fmt=%q mime=%q, want md and text/markdown", fmtUsed, gotMime)
	}
	data, err := os.ReadFile(outPath)
	if err != nil || string(data) != "# Exported MD\n" {
		t.Fatalf("exported file = %q, %v", string(data), err)
	}

	// Export text format to writer.
	var textBuf bytes.Buffer
	fmtUsed, err = ExportDocument(context.Background(), exp, "doc-exp", "txt", "", &textBuf, true)
	if err != nil || fmtUsed != "txt" || gotMime != "text/plain" {
		t.Fatalf("ExportDocument txt = %q, %q, %v", fmtUsed, gotMime, err)
	}

	// Refuse binary export to interactive TTY when --out is omitted.
	var buf bytes.Buffer
	if _, err := ExportDocument(context.Background(), exp, "doc-exp", "pdf", "", &buf, true); err == nil {
		t.Fatal("expected error refusing binary pdf output to TTY")
	}

	// Partial file is removed immediately when stream fails mid-flight.
	partialPath := filepath.Join(t.TempDir(), "partial.pdf")
	badExp := mockExporter{rc: &failingReadCloser{chunk: []byte("%PDF-1.4 partial")}}
	if _, err := ExportDocument(context.Background(), badExp, "doc-exp", "pdf", partialPath, nil, false); err == nil {
		t.Fatal("expected stream error")
	}
	if _, statErr := os.Stat(partialPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected partial file %q to be deleted, stat err = %v", partialPath, statErr)
	}
}

func TestExportDocumentPreservesExistingFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "existing.pdf")
	const original = "original content"
	if err := os.WriteFile(outPath, []byte(original), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	badExp := mockExporter{rc: &failingReadCloser{chunk: []byte("%PDF-1.4 partial")}}
	if _, err := ExportDocument(context.Background(), badExp, "doc-exp", "pdf", outPath, nil, false); err == nil {
		t.Fatal("expected stream error")
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile existing: %v", err)
	}
	if string(got) != original {
		t.Fatalf("existing file overwritten: got %q, want %q", string(got), original)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".gsvc-export-") {
			t.Fatalf("leftover temp file found: %s", entry.Name())
		}
	}
}

func TestReplaceSectionEmptyFinalBulletedHeadingKeepsBullet(t *testing.T) {
	var lastBatch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-bullet-end":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-bullet-end",
				"title":      "Bullet End",
				"revisionId": "rev-1",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main", "index": 0},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 7,
										"paragraph": map[string]any{
											"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1", "headingId": "h.1"},
											"bullet":         map[string]any{"listId": "list-1"},
											"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			_ = json.NewDecoder(r.Body).Decode(&lastBatch)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-bullet-end",
				"writeControl": map[string]any{"requiredRevisionId": "rev-2"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	res, err := cl.ReplaceSection(context.Background(), "doc-bullet-end", "", "", "Intro", 0, false, "Body", false, "", false)
	if err != nil {
		t.Fatalf("ReplaceSection: %v", err)
	}
	if res.Action != "section_replaced" {
		t.Fatalf("res = %+v", res)
	}

	reqs := lastBatch["requests"].([]any)
	ins := reqs[0].(map[string]any)["insertText"].(map[string]any)
	if ins["text"].(string) != "\nBody" {
		t.Fatalf("insertText = %+v, want leading newline before Body", ins)
	}
	var foundBodyDelBullet bool
	for i, rawReq := range reqs {
		reqMap := rawReq.(map[string]any)
		if delB, ok := reqMap["deleteParagraphBullets"].(map[string]any); ok {
			rng := delB["range"].(map[string]any)
			start := int64(rng["startIndex"].(float64))
			end := int64(rng["endIndex"].(float64))
			if start < 7 {
				t.Fatalf("deleteParagraphBullets [%d, %d) overlaps heading [1, 7): %+v", start, end, reqs)
			}
			if i > 0 && start == 7 && end == 12 {
				foundBodyDelBullet = true
			}
		}
	}
	if !foundBodyDelBullet {
		t.Fatalf("expected deleteParagraphBullets on inserted body [7, 12) after InsertText, got: %+v", reqs)
	}
}

func TestPass2RevisionFallbackWhenPass1OmitsWriteControl(t *testing.T) {
	batchCalls := 0
	getCalls := 0
	var pass2WriteControl map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-tbl-nowc":
			getCalls++
			if getCalls == 1 {
				_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-tbl-nowc", "rev-10"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-tbl-nowc",
				"revisionId": "rev-11",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 40,
										"table": map[string]any{
											"rows": 2, "columns": 2,
											"tableRows": []map[string]any{
												{"tableCells": []map[string]any{
													{"startIndex": 3, "content": []map[string]any{{"startIndex": 4, "endIndex": 5}}},
													{"startIndex": 6, "content": []map[string]any{{"startIndex": 7, "endIndex": 8}}},
												}},
												{"tableCells": []map[string]any{
													{"startIndex": 10, "content": []map[string]any{{"startIndex": 11, "endIndex": 12}}},
													{"startIndex": 13, "content": []map[string]any{{"startIndex": 14, "endIndex": 15}}},
												}},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			batchCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if batchCalls == 2 {
				pass2WriteControl, _ = body["writeControl"].(map[string]any)
			}
			// Omit writeControl in both responses to verify fallback to postDoc.RevisionId.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-tbl-nowc",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	res, err := cl.Update(context.Background(), "doc-tbl-nowc", "", "", "| A | B |\n| --- | --- |\n| 1 | 2 |", false, "", false)
	if err != nil {
		t.Fatalf("Update with table: %v", err)
	}
	if batchCalls != 2 {
		t.Fatalf("batchCalls = %d, want 2", batchCalls)
	}
	if pass2WriteControl == nil || pass2WriteControl["requiredRevisionId"] != "rev-11" {
		t.Fatalf("Pass 2 writeControl = %+v, want requiredRevisionId=rev-11", pass2WriteControl)
	}
	if res.RevisionID != "rev-11" {
		t.Fatalf("res.RevisionID = %q, want %q", res.RevisionID, "rev-11")
	}
}

func TestClearResetsBordersIndentTextStyleAndEmptyTabRevision(t *testing.T) {
	var lastBatch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-hr":
			// Tab containing only a horizontal rule on the immutable trailing newline [1, 2).
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-hr",
				"title":      "HR Only",
				"revisionId": "rev-hr",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 2,
										"paragraph": map[string]any{
											"paragraphStyle": map[string]any{
												"namedStyleType": "NORMAL_TEXT",
												"borderBottom":   map[string]any{"width": map[string]any{"magnitude": 1, "unit": "PT"}},
											},
											"elements": []map[string]any{{"startIndex": 1, "endIndex": 2, "textRun": map[string]any{"content": "\n"}}},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			_ = json.NewDecoder(r.Body).Decode(&lastBatch)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-hr",
				"writeControl": map[string]any{"requiredRevisionId": "rev-hr-2"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	res, err := cl.Clear(context.Background(), "doc-hr", "", "", "rev-hr")
	if err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if res.RevisionID != "rev-hr-2" {
		t.Fatalf("Clear RevisionID = %q, want rev-hr-2", res.RevisionID)
	}
	if lastBatch == nil {
		t.Fatal("expected Clear to call batchUpdate even on BodyEndIndex<=2 tab")
	}
	wc, _ := lastBatch["writeControl"].(map[string]any)
	if wc == nil || wc["requiredRevisionId"] != "rev-hr" {
		t.Fatalf("Clear writeControl = %+v, want requiredRevisionId=rev-hr", wc)
	}

	var sawParaReset, sawTextReset bool
	for _, raw := range lastBatch["requests"].([]any) {
		rm := raw.(map[string]any)
		if ups, ok := rm["updateParagraphStyle"].(map[string]any); ok {
			fields, _ := ups["fields"].(string)
			if strings.Contains(fields, "borderBottom") && strings.Contains(fields, "borderLeft") && strings.Contains(fields, "indentStart") {
				sawParaReset = true
			}
		}
		if uts, ok := rm["updateTextStyle"].(map[string]any); ok {
			fields, _ := uts["fields"].(string)
			if strings.Contains(fields, "bold") && strings.Contains(fields, "weightedFontFamily") {
				sawTextReset = true
			}
		}
	}
	if !sawParaReset || !sawTextReset {
		t.Fatalf("expected paragraph & text style resets in clearTabRequests, sawPara=%v sawText=%v reqs=%+v", sawParaReset, sawTextReset, lastBatch["requests"])
	}
}

func TestBulletBoundaryClearingAcrossAppendInsertAndSections(t *testing.T) {
	var lastBatch map[string]any
	bulletDoc := map[string]any{
		"documentId": "doc-b",
		"title":      "Bulleted",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"bullet":         map[string]any{"listId": "list-1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Sec 1\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 13,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"elements":       []map[string]any{{"startIndex": 7, "endIndex": 13, "textRun": map[string]any{"content": "Body1\n"}}},
								},
							},
							{
								"startIndex": 13, "endIndex": 19,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"bullet":         map[string]any{"listId": "list-2"},
									"elements":       []map[string]any{{"startIndex": 13, "endIndex": 19, "textRun": map[string]any{"content": "Sec 2\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-b":
			_ = json.NewEncoder(w).Encode(bulletDoc)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			_ = json.NewDecoder(r.Body).Decode(&lastBatch)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-b",
				"writeControl": map[string]any{"requiredRevisionId": "rev-2"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	assertDelBullet := func(name string, wantStart, wantEnd int64) {
		t.Helper()
		reqs := lastBatch["requests"].([]any)
		for _, raw := range reqs {
			if delB, ok := raw.(map[string]any)["deleteParagraphBullets"].(map[string]any); ok {
				rng := delB["range"].(map[string]any)
				s := int64(rng["startIndex"].(float64))
				e := int64(rng["endIndex"].(float64))
				if s == wantStart && e == wantEnd {
					return
				}
			}
		}
		t.Fatalf("%s: expected deleteParagraphBullets [%d, %d), got reqs=%+v", name, wantStart, wantEnd, reqs)
	}

	// Append at end (index 18 is in bulleted "Sec 2\n" [13,19)) -> inserts "\nNote" -> clears [19, 24).
	if _, err := cl.Append(ctx, "doc-b", "", "", "Note", false); err != nil {
		t.Fatalf("Append: %v", err)
	}
	assertDelBullet("Append", 19, 24)

	// Insert --at start (index 1 is in bulleted "Sec 1\n") -> inserts "Top\n" -> clears [1, 5).
	if _, err := cl.Insert(ctx, "doc-b", "", "", "start", "Top", false); err != nil {
		t.Fatalf("Insert start: %v", err)
	}
	assertDelBullet("Insert start", 1, 5)

	// AppendSection on "Sec 1" (EndIndex=13 is bulleted "Sec 2\n") -> inserts "Add\n" at 13 -> clears [13, 17).
	if _, err := cl.AppendSection(ctx, "doc-b", "", "", "Sec 1", 0, "Add", false); err != nil {
		t.Fatalf("AppendSection: %v", err)
	}
	assertDelBullet("AppendSection", 13, 17)

	// ReplaceSection on "Sec 1" (bounds [7, 13), next heading at 13 is bulleted) -> deletes [7,13), inserts "New\n" at 7 -> clears [7, 11).
	if _, err := cl.ReplaceSection(ctx, "doc-b", "", "", "Sec 1", 0, false, "New", false, "", false); err != nil {
		t.Fatalf("ReplaceSection: %v", err)
	}
	assertDelBullet("ReplaceSection", 7, 11)
}

func TestPass2RequiredRevisionOnAppendAndCreate(t *testing.T) {
	var pass2WC map[string]any
	batchCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents":
			_ = json.NewEncoder(w).Encode(map[string]any{"documentId": "doc-c", "title": "T", "revisionId": "rev-1"})
		case r.Method == http.MethodGet && (r.URL.Path == "/v1/documents/doc-c" || r.URL.Path == "/v1/documents/doc-a"):
			docID := strings.TrimPrefix(r.URL.Path, "/v1/documents/")
			if docID == "doc-a" && batchCount == 0 {
				_ = json.NewEncoder(w).Encode(sampleDocJSON("doc-a", "rev-pre"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": docID,
				"revisionId": "rev-post",
				"tabs": []map[string]any{
					{
						"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
						"documentTab": map[string]any{
							"body": map[string]any{
								"content": []map[string]any{
									{
										"startIndex": 1, "endIndex": 40,
										"table": map[string]any{
											"rows": 2, "columns": 1,
											"tableRows": []map[string]any{
												{"tableCells": []map[string]any{{"startIndex": 3, "content": []map[string]any{{"startIndex": 4, "endIndex": 5}}}}},
												{"tableCells": []map[string]any{{"startIndex": 7, "content": []map[string]any{{"startIndex": 8, "endIndex": 9}}}}},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			batchCount++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if batchCount%2 == 0 {
				pass2WC, _ = body["writeControl"].(map[string]any)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc-c",
				"writeControl": map[string]any{"requiredRevisionId": "rev-done"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()
	tableMD := "| A |\n| - |\n| 1 |\n"

	if _, err := cl.Create(ctx, "T", tableMD, false); err != nil {
		t.Fatalf("Create with table: %v", err)
	}
	if pass2WC == nil || pass2WC["requiredRevisionId"] != "rev-post" {
		t.Fatalf("Create Pass 2 writeControl = %+v, want requiredRevisionId=rev-post", pass2WC)
	}

	pass2WC = nil
	batchCount = 0
	if _, err := cl.Append(ctx, "doc-a", "", "", tableMD, false); err != nil {
		t.Fatalf("Append with table: %v", err)
	}
	if pass2WC == nil || pass2WC["requiredRevisionId"] != "rev-post" {
		t.Fatalf("Append Pass 2 writeControl = %+v, want requiredRevisionId=rev-post", pass2WC)
	}
}

func TestCreatePartialFailureIncludesDocumentIDAndURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId": "doc-orphan",
				"title":      "Orphan",
				"revisionId": "rev-1",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"internal error"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	_, err := cl.Create(context.Background(), "Orphan", "# Initial content", false)
	if err == nil {
		t.Fatal("expected error when initial write fails")
	}
	if !strings.Contains(err.Error(), "doc-orphan") || !strings.Contains(err.Error(), docURL("doc-orphan")) {
		t.Fatalf("expected error to include created doc ID and URL, got: %v", err)
	}
}

func TestSectionReadAndGuardIncludeTrailingOneUnitParagraph(t *testing.T) {
	hrDoc := map[string]any{
		"documentId": "doc-hr",
		"title":      "Trailing HR",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{
										"namedStyleType": "NORMAL_TEXT",
										"borderBottom":   map[string]any{"width": map[string]any{"magnitude": 1, "unit": "PT"}},
									},
									"elements": []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	posDoc := map[string]any{
		"documentId": "doc-pos",
		"title":      "Trailing Positioned",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle":      map[string]any{"namedStyleType": "NORMAL_TEXT"},
									"positionedObjectIds": []string{"kix.float1"},
									"elements":            []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/documents/doc-hr":
			_ = json.NewEncoder(w).Encode(hrDoc)
		case "/v1/documents/doc-pos":
			_ = json.NewEncoder(w).Encode(posDoc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	// Section read must render trailing HR at [bodyLimit, bodyEnd).
	content, err := cl.Read(ctx, "doc-hr", "", "", "markdown", "Intro", 0, false)
	if err != nil {
		t.Fatalf("Read section with trailing HR: %v", err)
	}
	if content.Markdown != "---" {
		t.Fatalf("section Markdown = %q, want %q", content.Markdown, "---")
	}

	// Section replace must block on trailing PositionedObjectIds at [bodyLimit, bodyEnd) without --force.
	_, err = cl.ReplaceSection(ctx, "doc-pos", "", "", "Intro", 0, false, "Safe replacement", false, "", false)
	if _, ok := errors.AsType[*NonMarkdownGuardError](err); !ok {
		t.Fatalf("expected NonMarkdownGuardError for trailing positioned object, got %v", err)
	}
}

func TestReplaceFinalSectionEmptyResetsStylesAndClearsHR(t *testing.T) {
	subHeadingDoc := map[string]any{
		"documentId": "doc-sub",
		"title":      "Sub",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 12,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_2"},
									"elements":       []map[string]any{{"startIndex": 7, "endIndex": 12, "textRun": map[string]any{"content": "SubH\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	hrOnlyDoc := map[string]any{
		"documentId": "doc-hronly",
		"title":      "HROnly",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{
										"namedStyleType": "NORMAL_TEXT",
										"borderBottom":   map[string]any{"width": map[string]any{"magnitude": 1, "unit": "PT"}},
									},
									"elements": []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	loneHeadingDoc := map[string]any{
		"documentId": "doc-lone",
		"title":      "Lone",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	var batchReqs []map[string]any
	batchCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-sub":
			_ = json.NewEncoder(w).Encode(subHeadingDoc)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-hronly":
			_ = json.NewEncoder(w).Encode(hrOnlyDoc)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-lone":
			_ = json.NewEncoder(w).Encode(loneHeadingDoc)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			batchCalls++
			var body struct {
				Requests []map[string]any `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			batchReqs = body.Requests
			_ = json.NewEncoder(w).Encode(map[string]any{
				"documentId":   "doc",
				"writeControl": map[string]any{"requiredRevisionId": "rev-2"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	assertStyleReset := func(label string, wantStart int64) {
		t.Helper()
		var sawParaReset, sawTextReset bool
		for _, req := range batchReqs {
			if ups, ok := req["updateParagraphStyle"].(map[string]any); ok {
				rng := ups["range"].(map[string]any)
				ps := ups["paragraphStyle"].(map[string]any)
				fields := ups["fields"].(string)
				if int64(rng["startIndex"].(float64)) == wantStart &&
					int64(rng["endIndex"].(float64)) == wantStart+1 &&
					ps["namedStyleType"] == "NORMAL_TEXT" &&
					strings.Contains(fields, "indentFirstLine") &&
					strings.Contains(fields, "borderBottom") {
					sawParaReset = true
				}
			}
			if uts, ok := req["updateTextStyle"].(map[string]any); ok {
				rng := uts["range"].(map[string]any)
				fields := uts["fields"].(string)
				if int64(rng["startIndex"].(float64)) == wantStart &&
					int64(rng["endIndex"].(float64)) == wantStart+1 &&
					strings.Contains(fields, "underline") {
					sawTextReset = true
				}
			}
		}
		if !sawParaReset || !sawTextReset {
			t.Fatalf("%s: expected NORMAL_TEXT + baseline text style reset at [%d,%d), reqs=%+v", label, wantStart, wantStart+1, batchReqs)
		}
	}

	// (a) Emptying final section containing ## SubH must reset [7, 8) to NORMAL_TEXT.
	if _, err := cl.ReplaceSection(ctx, "doc-sub", "", "", "Intro", 0, false, "", false, "", false); err != nil {
		t.Fatalf("ReplaceSection doc-sub: %v", err)
	}
	assertStyleReset("doc-sub", 7)

	// (b) Emptying final section whose only body is trailing HR [7, 8) must reset [7, 8) to clear borderBottom.
	batchReqs = nil
	if _, err := cl.ReplaceSection(ctx, "doc-hronly", "", "", "Intro", 0, false, "   \n", false, "", false); err != nil {
		t.Fatalf("ReplaceSection doc-hronly: %v", err)
	}
	assertStyleReset("doc-hronly", 7)

	// (c) Emptying body of a lone final heading (no body paragraphs) must be a no-op (not reset heading style).
	batchCalls = 0
	batchReqs = nil
	if _, err := cl.ReplaceSection(ctx, "doc-lone", "", "", "Intro", 0, false, "", false, "", false); err != nil {
		t.Fatalf("ReplaceSection doc-lone: %v", err)
	}
	if batchCalls != 0 {
		t.Fatalf("expected 0 batchUpdate calls when emptying body of lone final heading, got %d (%+v)", batchCalls, batchReqs)
	}
}

func TestAppendAndClearTrailingHRAndIndentFirstLine(t *testing.T) {
	hrDoc := map[string]any{
		"documentId": "doc-hr2",
		"title":      "Trailing HR",
		"revisionId": "rev-1",
		"tabs": []map[string]any{
			{
				"tabProperties": map[string]any{"tabId": "t.0", "title": "Main"},
				"documentTab": map[string]any{
					"body": map[string]any{
						"content": []map[string]any{
							{
								"startIndex": 1, "endIndex": 7,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{"namedStyleType": "HEADING_1"},
									"elements":       []map[string]any{{"startIndex": 1, "endIndex": 7, "textRun": map[string]any{"content": "Intro\n"}}},
								},
							},
							{
								"startIndex": 7, "endIndex": 8,
								"paragraph": map[string]any{
									"paragraphStyle": map[string]any{
										"namedStyleType": "NORMAL_TEXT",
										"borderBottom":   map[string]any{"width": map[string]any{"magnitude": 1, "unit": "PT"}},
									},
									"elements": []map[string]any{{"startIndex": 7, "endIndex": 8, "textRun": map[string]any{"content": "\n"}}},
								},
							},
						},
					},
				},
			},
		},
	}

	var lastReqs []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents/doc-hr2":
			_ = json.NewEncoder(w).Encode(hrDoc)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			var body struct {
				Requests []map[string]any `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastReqs = body.Requests
			_ = json.NewEncoder(w).Encode(map[string]any{"documentId": "doc-hr2", "writeControl": map[string]any{"requiredRevisionId": "rev-2"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := testClient(t, srv)
	ctx := context.Background()

	// Append after trailing HR must insert leading "\n" so HR is preserved.
	if _, err := cl.Append(ctx, "doc-hr2", "", "", "After HR", false); err != nil {
		t.Fatalf("Append after HR: %v", err)
	}
	ins := lastReqs[0]["insertText"].(map[string]any)
	if ins["text"] != "\nAfter HR" {
		t.Fatalf("Append after HR insertText = %q, want %q", ins["text"], "\nAfter HR")
	}

	// Clear must include indentFirstLine in UpdateParagraphStyle fields and underline in UpdateTextStyle fields.
	if _, err := cl.Clear(ctx, "doc-hr2", "", "", ""); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	var sawIndentFirstLine, sawUnderline bool
	for _, req := range lastReqs {
		if ups, ok := req["updateParagraphStyle"].(map[string]any); ok {
			if strings.Contains(ups["fields"].(string), "indentFirstLine") {
				sawIndentFirstLine = true
			}
		}
		if uts, ok := req["updateTextStyle"].(map[string]any); ok {
			if strings.Contains(uts["fields"].(string), "underline") {
				sawUnderline = true
			}
		}
	}
	if !sawIndentFirstLine || !sawUnderline {
		t.Fatalf("Clear missing indentFirstLine (%v) or underline (%v): %+v", sawIndentFirstLine, sawUnderline, lastReqs)
	}
}
