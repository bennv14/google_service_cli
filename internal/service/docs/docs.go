package docs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	docsapi "google.golang.org/api/docs/v1"
	driveapi "google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

const (
	// ScopeDocuments grants read/write access to Google Docs.
	ScopeDocuments = docsapi.DocumentsScope
	// ScopeReadonly grants read-only access to Google Docs.
	ScopeReadonly = docsapi.DocumentsReadonlyScope
	// ScopeDriveReadonly grants read-only Drive access for exporting Docs.
	ScopeDriveReadonly = driveapi.DriveReadonlyScope
)

// OAuthScopes is the minimal set of OAuth scopes required by gsvc docs.
var OAuthScopes = []string{ScopeDocuments, ScopeReadonly, ScopeDriveReadonly}

// NonMarkdownGuardError indicates an overwrite was blocked because the target
// scope contains non-Markdown elements (images, footnotes, chips, etc.).
type NonMarkdownGuardError struct {
	Report    NonMarkdownReport
	IsSection bool
	ForEdit   bool
}

func (e *NonMarkdownGuardError) Error() string {
	scope := "document tab"
	hint := "pass --force to overwrite anyway, or use 'gsvc docs section replace' to edit a clean section"
	if e.IsSection {
		scope = "target section"
		hint = "pass --force to overwrite anyway"
	} else if e.ForEdit {
		hint = "pass --force to overwrite anyway, or use 'gsvc docs edit <doc> --section <heading>' to edit a clean section"
	}
	return fmt.Sprintf("refusing to overwrite %s containing %d non-Markdown element(s) (%s): %s",
		scope, e.Report.Total, e.Report.Summary(), hint)
}

// Exporter streams exported document bytes for a given MIME type.
type Exporter interface {
	Export(ctx context.Context, docID, mimeType string) (io.ReadCloser, error)
}

// DriveExporter implements Exporter via the Google Drive v3 Export API.
type DriveExporter struct {
	svc *driveapi.Service
}

// NewDriveExporter builds a DriveExporter using the provided authenticated HTTP client.
func NewDriveExporter(ctx context.Context, hc *http.Client, opts ...option.ClientOption) (*DriveExporter, error) {
	all := append([]option.ClientOption{option.WithHTTPClient(hc)}, opts...)
	svc, err := driveapi.NewService(ctx, all...)
	if err != nil {
		return nil, err
	}
	return &DriveExporter{svc: svc}, nil
}

// Export streams a Google Doc exported as mimeType from Drive v3.
func (e *DriveExporter) Export(ctx context.Context, docID, mimeType string) (io.ReadCloser, error) {
	resp, err := e.svc.Files.Export(docID, mimeType).Context(ctx).Download()
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// resolveExportFormat normalizes --format or infers it from --out extension (default: "md").
func resolveExportFormat(format, outPath string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "" && outPath != "" {
		switch strings.ToLower(filepath.Ext(outPath)) {
		case ".md", ".markdown":
			f = "md"
		case ".txt":
			f = "txt"
		case ".pdf":
			f = "pdf"
		case ".docx":
			f = "docx"
		case ".html", ".htm":
			f = "html"
		}
	}
	if f == "" {
		f = "md"
	}
	switch f {
	case "md", "markdown":
		return "md", nil
	case "txt":
		return "txt", nil
	case "pdf":
		return "pdf", nil
	case "docx":
		return "docx", nil
	case "html", "htm":
		return "html", nil
	default:
		return "", fmt.Errorf("invalid --format %q: use md, txt, pdf, docx, or html", format)
	}
}

func exportMIMEType(format string) (string, error) {
	switch format {
	case "md":
		return "text/markdown", nil
	case "txt":
		return "text/plain", nil
	case "pdf":
		return "application/pdf", nil
	case "docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", nil
	case "html":
		return "text/html", nil
	default:
		return "", fmt.Errorf("unsupported export format %q", format)
	}
}

func isBinaryExportFormat(format string) bool {
	return format == "pdf" || format == "docx"
}

// ExportDocument exports a Google Doc to outPath or outWriter, deleting partial files on failure.
func ExportDocument(ctx context.Context, exp Exporter, docID, format, outPath string, outWriter io.Writer, isTTY bool) (string, error) {
	resolvedFmt, err := resolveExportFormat(format, outPath)
	if err != nil {
		return "", err
	}
	mimeType, err := exportMIMEType(resolvedFmt)
	if err != nil {
		return "", err
	}
	if isBinaryExportFormat(resolvedFmt) && outPath == "" && isTTY {
		return "", fmt.Errorf("refusing to write binary %s output to a terminal: specify --out <file> or redirect stdout", resolvedFmt)
	}
	if outPath == "" && outWriter == nil {
		return "", errors.New("outPath or outWriter must be provided")
	}

	rc, err := exp.Export(ctx, docID, mimeType)
	if err != nil {
		return "", err
	}
	defer rc.Close()

	if outPath == "" {
		if _, err := io.Copy(outWriter, rc); err != nil {
			return "", fmt.Errorf("failed to write exported document: %w", err)
		}
		return resolvedFmt, nil
	}

	cleaned := CleanPath(outPath)
	dir := filepath.Dir(cleaned)
	tmp, err := os.CreateTemp(dir, ".gsvc-export-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary export file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()

	if _, err := io.Copy(tmp, rc); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to write exported file %q: %w", cleaned, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to close exported file %q: %w", cleaned, err)
	}
	if err := os.Rename(tmpPath, cleaned); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("failed to finalize exported file %q: %w", cleaned, err)
	}
	return resolvedFmt, nil
}

// validateInsertAt parses --at ("start", "end", or positive UTF-16 integer index).
func validateInsertAt(at string) (string, int64, error) {
	v := strings.ToLower(strings.TrimSpace(at))
	switch v {
	case "", "start":
		return "start", 1, nil
	case "end":
		return "end", 0, nil
	default:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			return "", 0, fmt.Errorf("invalid --at %q: use start, end, or a positive UTF-16 index (>= 1)", at)
		}
		return "index", n, nil
	}
}

// Client wraps the Google Docs v1 API service.
type Client struct {
	svc *docsapi.Service
}

// NewClient creates a new Google Docs v1 API Client.
func NewClient(ctx context.Context, hc *http.Client, opts ...option.ClientOption) (*Client, error) {
	all := append([]option.ClientOption{option.WithHTTPClient(hc)}, opts...)
	svc, err := docsapi.NewService(ctx, all...)
	if err != nil {
		return nil, err
	}
	return &Client{svc: svc}, nil
}

// GetDocument fetches the document with IncludeTabsContent(true).
func (c *Client) GetDocument(ctx context.Context, docID string) (*docsapi.Document, error) {
	return c.svc.Documents.Get(docID).IncludeTabsContent(true).Context(ctx).Do()
}

func (c *Client) batchUpdate(ctx context.Context, docID string, reqs []*docsapi.Request, requiredRevision string) (*docsapi.BatchUpdateDocumentResponse, error) {
	body := &docsapi.BatchUpdateDocumentRequest{
		Requests: reqs,
	}
	if requiredRevision != "" {
		body.WriteControl = &docsapi.WriteControl{RequiredRevisionId: requiredRevision}
	}
	return c.svc.Documents.BatchUpdate(docID, body).Context(ctx).Do()
}

func extractRevisionID(res *docsapi.BatchUpdateDocumentResponse, fallback string) string {
	if res != nil && res.WriteControl != nil && res.WriteControl.RequiredRevisionId != "" {
		return res.WriteControl.RequiredRevisionId
	}
	return fallback
}

func compileInput(content string, plain bool) CompiledDoc {
	if plain {
		return CompilePlainText(content)
	}
	return CompileMarkdown(content)
}

func hasBulletAtIndex(body *docsapi.Body, idx int64) bool {
	if body == nil {
		return false
	}
	for _, elem := range body.Content {
		if elem.Paragraph != nil && elem.StartIndex <= idx && idx < elem.EndIndex {
			return elem.Paragraph.Bullet != nil
		}
	}
	return false
}

// clearTabRequests builds the request sequence that clears all content in tab
// and resets the remaining empty paragraph's bullets and style to NORMAL_TEXT.
func clearTabRequests(tab *ResolvedTab) []*docsapi.Request {
	bodyEnd := tab.BodyEndIndex()
	var reqs []*docsapi.Request
	if bodyEnd > 2 {
		reqs = append(reqs, &docsapi.Request{
			DeleteContentRange: &docsapi.DeleteContentRangeRequest{
				Range: &docsapi.Range{StartIndex: 1, EndIndex: bodyEnd - 1, TabId: tab.TabID},
			},
		})
	}
	if hasBulletAtIndex(tab.Body, 1) || hasBulletAtIndex(tab.Body, bodyEnd-1) {
		reqs = append(reqs, &docsapi.Request{
			DeleteParagraphBullets: &docsapi.DeleteParagraphBulletsRequest{
				Range: &docsapi.Range{StartIndex: 1, EndIndex: 2, TabId: tab.TabID},
			},
		})
	}
	reqs = append(reqs, &docsapi.Request{
		UpdateParagraphStyle: &docsapi.UpdateParagraphStyleRequest{
			Range:          &docsapi.Range{StartIndex: 1, EndIndex: 2, TabId: tab.TabID},
			ParagraphStyle: &docsapi.ParagraphStyle{NamedStyleType: "NORMAL_TEXT"},
			Fields:         paragraphStyleResetFields,
		},
	})
	reqs = append(reqs, makeBaselineTextStyleResetRequest(1, 2, tab.TabID))
	return reqs
}

func (c *Client) executeCompiledWrite(
	ctx context.Context,
	docID string,
	tabID string,
	prefixReqs []*docsapi.Request,
	compiled CompiledDoc,
	baseIndex int64,
	preTableCount int,
	opts BuildOpts,
	requiredRevision string,
	fallbackRevision string,
	skipPass2Rev bool,
) (revID string, insertedLen int64, err error) {
	pass1, insertedLen := BuildPass1Requests(compiled, baseIndex, opts)
	allPass1 := make([]*docsapi.Request, 0, len(prefixReqs)+len(pass1))
	allPass1 = append(allPass1, prefixReqs...)
	allPass1 = append(allPass1, pass1...)

	if len(allPass1) == 0 {
		return fallbackRevision, 0, nil
	}

	res1, err := c.batchUpdate(ctx, docID, allPass1, requiredRevision)
	if err != nil {
		return "", 0, err
	}
	res1Rev := extractRevisionID(res1, "")
	revID = res1Rev
	if revID == "" {
		revID = fallbackRevision
	}

	if len(compiled.Tables) == 0 {
		return revID, insertedLen, nil
	}

	// Pass 2: fetch updated doc, locate newly inserted tables, populate cells in reverse order.
	postDoc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return revID, insertedLen, err
	}
	if res1Rev == "" && postDoc.RevisionId != "" {
		revID = postDoc.RevisionId
	}
	postTab, err := ResolveTab(postDoc, tabID, "")
	if err != nil {
		return revID, insertedLen, err
	}
	pass2Reqs, err := BuildPass2TableRequests(compiled, preTableCount, postTab, postTab.TabID)
	if err != nil {
		return revID, insertedLen, err
	}
	if len(pass2Reqs) == 0 {
		return revID, insertedLen, nil
	}
	pass2Rev := ""
	if !skipPass2Rev {
		if requiredRevision != "" && res1Rev != "" {
			pass2Rev = res1Rev
		} else if postDoc.RevisionId != "" {
			pass2Rev = postDoc.RevisionId
		} else {
			pass2Rev = res1Rev
		}
	}
	res2, err := c.batchUpdate(ctx, docID, pass2Reqs, pass2Rev)
	if err != nil {
		return revID, insertedLen, err
	}
	return extractRevisionID(res2, revID), insertedLen, nil
}

// Create creates a new Google Doc and optionally initializes it with content.
func (c *Client) Create(ctx context.Context, title, content string, plain bool) (*DocumentMeta, error) {
	created, err := c.svc.Documents.Create(&docsapi.Document{Title: title}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}
	resTitle := created.Title
	if resTitle == "" {
		resTitle = title
	}
	revID := created.RevisionId

	if content != "" {
		compiled := compileInput(content, plain)
		revID, _, err = c.executeCompiledWrite(
			ctx, created.DocumentId, "", nil, compiled, 1, 0,
			BuildOpts{}, "", revID, false,
		)
		if err != nil {
			return nil, fmt.Errorf("created document %s (%s) but failed to write initial content: %w",
				created.DocumentId, docURL(created.DocumentId), err)
		}
	}

	return &DocumentMeta{
		DocumentID: created.DocumentId,
		Title:      resTitle,
		URL:        docURL(created.DocumentId),
		RevisionID: revID,
	}, nil
}

// Info fetches document metadata and flattened tab listing.
func (c *Client) Info(ctx context.Context, docID string) (*DocumentInfo, error) {
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	flat := FlattenTabs(doc)
	tabs := make([]TabSummary, 0, len(flat))
	for _, t := range flat {
		tabs = append(tabs, t.Summary())
	}
	return &DocumentInfo{
		DocumentID: doc.DocumentId,
		Title:      doc.Title,
		URL:        docURL(doc.DocumentId),
		RevisionID: doc.RevisionId,
		Tabs:       tabs,
	}, nil
}

// Read renders a tab (or a targeted heading section) to Markdown, plain text, and structured JSON.
func (c *Client) Read(ctx context.Context, docID, tabFlag, urlTabID, format, sectionQuery string, sectionIndex int, includeHeading bool) (*DocumentContent, error) {
	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	if fmtNorm == "" {
		fmtNorm = "markdown"
	}
	if fmtNorm != "markdown" && fmtNorm != "text" {
		return nil, fmt.Errorf("invalid --format %q: use markdown or text", format)
	}
	if sectionQuery != "" && strings.TrimSpace(sectionQuery) == "" {
		return nil, errors.New("section heading cannot be empty")
	}
	if sectionQuery == "" && includeHeading {
		return nil, errors.New("--include-heading requires --section")
	}
	if sectionQuery == "" && sectionIndex > 0 {
		return nil, errors.New("--index requires --section")
	}

	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}

	headings := ExtractSections(tab.Body)
	var (
		bounds     *IndexRange
		matchedSec *SectionInfo
	)
	if sectionQuery != "" {
		sec, err := ResolveSection(headings, sectionQuery, sectionIndex)
		if err != nil {
			return nil, err
		}
		r := sectionReadRange(headings, sec, tab.BodyEndIndex(), includeHeading)
		bounds = &r
		matchedSec = &sec
	}

	rendered := RenderRange(tab, bounds)
	return &DocumentContent{
		DocumentID:       doc.DocumentId,
		Title:            doc.Title,
		RevisionID:       doc.RevisionId,
		Tab:              tab.Summary(),
		Section:          matchedSec,
		Format:           fmtNorm,
		Markdown:         rendered.Markdown,
		PlainText:        rendered.Text,
		Headings:         headings,
		NonMarkdownCount: rendered.NonMarkdown.Total,
	}, nil
}

// Append appends Markdown or plain text to the end of the resolved tab.
func (c *Client) Append(ctx context.Context, docID, tabFlag, urlTabID, content string, plain bool) (*WriteResult, error) {
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}

	insertIdx := tab.BodyEndIndex() - 1
	compiled := compileInput(content, plain)
	preTables := countTablesBefore(tab.Body, insertIdx)
	revID, insertedLen, err := c.executeCompiledWrite(
		ctx, docID, tab.TabID, nil, compiled, insertIdx, preTables,
		BuildOpts{
			TabID:          tab.TabID,
			LeadingNewline: needsLeadingNewline(tab.Body),
			ClearBullets:   hasBulletAtIndex(tab.Body, insertIdx),
		},
		"", doc.RevisionId, false,
	)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID:     docID,
		TabID:          tab.TabID,
		Action:         "appended",
		RevisionID:     revID,
		InsertedLength: insertedLen,
	}, nil
}

// Insert inserts Markdown or plain text at start, end, or an explicit UTF-16 index.
func (c *Client) Insert(ctx context.Context, docID, tabFlag, urlTabID, at, content string, plain bool) (*WriteResult, error) {
	kind, explicitIdx, err := validateInsertAt(at)
	if err != nil {
		return nil, err
	}
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}

	bodyEnd := tab.BodyEndIndex()
	maxValidIdx := bodyEnd - 1
	var (
		insertIdx int64
		opts      = BuildOpts{TabID: tab.TabID}
	)
	switch kind {
	case "start":
		insertIdx = 1
		opts.TrailingNewline = bodyEnd > 2
		opts.ClearBullets = hasBulletAtIndex(tab.Body, 1)
	case "end":
		insertIdx = maxValidIdx
		opts.LeadingNewline = needsLeadingNewline(tab.Body)
		opts.ClearBullets = hasBulletAtIndex(tab.Body, maxValidIdx)
	case "index":
		if explicitIdx < 1 || explicitIdx > maxValidIdx {
			return nil, fmt.Errorf("index %d out of range for tab body (valid range: 1..%d)", explicitIdx, maxValidIdx)
		}
		insertIdx = explicitIdx
	}

	compiled := compileInput(content, plain)
	preTables := countTablesBefore(tab.Body, insertIdx)
	revID, insertedLen, err := c.executeCompiledWrite(
		ctx, docID, tab.TabID, nil, compiled, insertIdx, preTables,
		opts, "", doc.RevisionId, false,
	)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID:     docID,
		TabID:          tab.TabID,
		Action:         "inserted",
		RevisionID:     revID,
		InsertedLength: insertedLen,
	}, nil
}

// Replace performs a native ReplaceAllTextRequest across all tabs or one targeted tab.
func (c *Client) Replace(ctx context.Context, docID, tabFlag, urlTabID, find, replace string, matchCase bool) (*ReplaceResult, error) {
	if find == "" {
		return nil, errors.New("find text cannot be empty")
	}

	var (
		tabID    string
		criteria *docsapi.TabsCriteria
	)
	if strings.TrimSpace(tabFlag) != "" || strings.TrimSpace(urlTabID) != "" {
		doc, err := c.GetDocument(ctx, docID)
		if err != nil {
			return nil, err
		}
		tab, err := ResolveTab(doc, tabFlag, urlTabID)
		if err != nil {
			return nil, err
		}
		tabID = tab.TabID
		if tabID != "" {
			criteria = &docsapi.TabsCriteria{TabIds: []string{tabID}}
		}
	}

	req := &docsapi.Request{
		ReplaceAllText: &docsapi.ReplaceAllTextRequest{
			ContainsText: &docsapi.SubstringMatchCriteria{
				Text:      find,
				MatchCase: matchCase,
			},
			ReplaceText:  replace,
			TabsCriteria: criteria,
		},
	}

	res, err := c.batchUpdate(ctx, docID, []*docsapi.Request{req}, "")
	if err != nil {
		return nil, err
	}

	var changed int64
	if len(res.Replies) > 0 && res.Replies[0].ReplaceAllText != nil {
		changed = res.Replies[0].ReplaceAllText.OccurrencesChanged
	}
	return &ReplaceResult{
		DocumentID:         docID,
		TabID:              tabID,
		Find:               find,
		Replace:            replace,
		OccurrencesChanged: changed,
		RevisionID:         extractRevisionID(res, ""),
	}, nil
}

// Update replaces the full body content of a tab with optimistic concurrency and non-Markdown safety checks.
func (c *Client) Update(ctx context.Context, docID, tabFlag, urlTabID, content string, plain bool, revisionFlag string, force bool) (*WriteResult, error) {
	if revisionFlag != "" && force {
		return nil, errors.New("cannot combine --revision and --force")
	}
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}
	if !force {
		if report := RenderTab(tab).NonMarkdown; report.Total > 0 {
			return nil, &NonMarkdownGuardError{Report: report, IsSection: false}
		}
	}

	requiredRev := ""
	if !force {
		if revisionFlag != "" {
			requiredRev = revisionFlag
		} else {
			requiredRev = doc.RevisionId
		}
	}
	return c.applyTabUpdate(ctx, docID, tab, content, plain, requiredRev, force)
}

func (c *Client) applyTabUpdate(ctx context.Context, docID string, tab *ResolvedTab, content string, plain bool, requiredRevision string, force bool) (*WriteResult, error) {
	prefix := clearTabRequests(tab)

	compiled := compileInput(content, plain)
	revID, insertedLen, err := c.executeCompiledWrite(
		ctx, docID, tab.TabID, prefix, compiled, 1, 0,
		BuildOpts{TabID: tab.TabID}, requiredRevision, requiredRevision, force,
	)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID:     docID,
		TabID:          tab.TabID,
		Action:         "updated",
		RevisionID:     revID,
		InsertedLength: insertedLen,
	}, nil
}

// Clear removes all body content from the resolved tab while preserving the tab itself.
func (c *Client) Clear(ctx context.Context, docID, tabFlag, urlTabID, revisionFlag string) (*WriteResult, error) {
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}

	reqs := clearTabRequests(tab)
	res, err := c.batchUpdate(ctx, docID, reqs, revisionFlag)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID: docID,
		TabID:      tab.TabID,
		Action:     "cleared",
		RevisionID: extractRevisionID(res, doc.RevisionId),
	}, nil
}

// ListSections returns the heading outline of the resolved tab.
func (c *Client) ListSections(ctx context.Context, docID, tabFlag, urlTabID string) (*SectionList, error) {
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}
	return &SectionList{
		DocumentID: doc.DocumentId,
		TabID:      tab.TabID,
		Sections:   ExtractSections(tab.Body),
	}, nil
}

// ReplaceSection replaces the body (or heading + body) of a single section without disturbing other content.
func (c *Client) ReplaceSection(ctx context.Context, docID, tabFlag, urlTabID, headingQuery string, headingIndex int, includeHeading bool, content string, plain bool, revisionFlag string, force bool) (*WriteResult, error) {
	if strings.TrimSpace(headingQuery) == "" {
		return nil, errors.New("section heading cannot be empty")
	}
	if revisionFlag != "" && force {
		return nil, errors.New("cannot combine --revision and --force")
	}
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}
	headings := ExtractSections(tab.Body)
	sec, err := ResolveSection(headings, headingQuery, headingIndex)
	if err != nil {
		return nil, err
	}

	readBounds := sectionReadRange(headings, sec, tab.BodyEndIndex(), includeHeading)
	if !force {
		if report := RenderRange(tab, &readBounds).NonMarkdown; report.Total > 0 {
			return nil, &NonMarkdownGuardError{Report: report, IsSection: true}
		}
	}

	requiredRev := ""
	if !force {
		if revisionFlag != "" {
			requiredRev = revisionFlag
		} else {
			requiredRev = doc.RevisionId
		}
	}
	return c.applySectionReplace(ctx, docID, tab, sec, sectionReachesTabEnd(headings, sec), includeHeading, content, plain, requiredRev, force)
}

func (c *Client) applySectionReplace(ctx context.Context, docID string, tab *ResolvedTab, sec SectionInfo, reachesEnd bool, includeHeading bool, content string, plain bool, requiredRevision string, force bool) (*WriteResult, error) {
	bodyLimit := max(int64(1), tab.BodyEndIndex()-1)
	bounds := sectionRange(sec, includeHeading)

	compiled := compileInput(content, plain)
	hasContent := compiled.Text != "" || len(compiled.ParagraphStyles) > 0 || len(compiled.Tables) > 0

	var prefix []*docsapi.Request
	if bounds.Start < bounds.End {
		prefix = append(prefix, &docsapi.Request{
			DeleteContentRange: &docsapi.DeleteContentRangeRequest{
				Range: &docsapi.Range{StartIndex: bounds.Start, EndIndex: bounds.End, TabId: tab.TabID},
			},
		})
	}
	if !hasContent {
		if reachesEnd && (includeHeading || sec.HeadingEndIndex <= sec.BodyStartIndex) {
			if hasBulletAtIndex(tab.Body, bounds.Start) || hasBulletAtIndex(tab.Body, bodyLimit) {
				prefix = append(prefix, &docsapi.Request{
					DeleteParagraphBullets: &docsapi.DeleteParagraphBulletsRequest{
						Range: &docsapi.Range{StartIndex: bounds.Start, EndIndex: bounds.Start + 1, TabId: tab.TabID},
					},
				})
			}
			prefix = append(prefix, &docsapi.Request{
				UpdateParagraphStyle: &docsapi.UpdateParagraphStyleRequest{
					Range:          &docsapi.Range{StartIndex: bounds.Start, EndIndex: bounds.Start + 1, TabId: tab.TabID},
					ParagraphStyle: &docsapi.ParagraphStyle{NamedStyleType: "NORMAL_TEXT"},
					Fields:         paragraphStyleResetFields,
				},
			})
			prefix = append(prefix, makeBaselineTextStyleResetRequest(bounds.Start, bounds.Start+1, tab.TabID))
		}
	} else if bounds.Start < bounds.End && reachesEnd && (hasBulletAtIndex(tab.Body, bounds.Start) || hasBulletAtIndex(tab.Body, bodyLimit)) {
		prefix = append(prefix, &docsapi.Request{
			DeleteParagraphBullets: &docsapi.DeleteParagraphBulletsRequest{
				Range: &docsapi.Range{StartIndex: bounds.Start, EndIndex: bounds.Start + 1, TabId: tab.TabID},
			},
		})
	}

	// When replacing the body of a heading that is literally the final paragraph
	// (no following newline paragraph), HeadingEndIndex > BodyStartIndex; prepend "\n"
	// so replacement starts on a new paragraph below the heading.
	leadingNL := !includeHeading && sec.HeadingEndIndex > sec.BodyStartIndex && hasContent
	trailingNL := !reachesEnd && hasContent
	clearBullets := (!reachesEnd && hasBulletAtIndex(tab.Body, bounds.End)) ||
		(leadingNL && hasBulletAtIndex(tab.Body, bounds.Start)) ||
		(bounds.Start == bounds.End && !leadingNL && hasBulletAtIndex(tab.Body, bounds.Start))

	preTables := countTablesBefore(tab.Body, bounds.Start)
	revID, insertedLen, err := c.executeCompiledWrite(
		ctx, docID, tab.TabID, prefix, compiled, bounds.Start, preTables,
		BuildOpts{
			TabID:           tab.TabID,
			LeadingNewline:  leadingNL,
			TrailingNewline: trailingNL,
			ClearBullets:    clearBullets,
		},
		requiredRevision, requiredRevision, force,
	)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID:     docID,
		TabID:          tab.TabID,
		Section:        sec.Path,
		Action:         "section_replaced",
		RevisionID:     revID,
		InsertedLength: insertedLen,
	}, nil
}

// AppendSection appends Markdown or plain text to the end of a single section.
func (c *Client) AppendSection(ctx context.Context, docID, tabFlag, urlTabID, headingQuery string, headingIndex int, content string, plain bool) (*WriteResult, error) {
	if strings.TrimSpace(headingQuery) == "" {
		return nil, errors.New("section heading cannot be empty")
	}
	doc, err := c.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	tab, err := ResolveTab(doc, tabFlag, urlTabID)
	if err != nil {
		return nil, err
	}
	headings := ExtractSections(tab.Body)
	sec, err := ResolveSection(headings, headingQuery, headingIndex)
	if err != nil {
		return nil, err
	}

	compiled := compileInput(content, plain)
	opts := BuildOpts{
		TabID:        tab.TabID,
		ClearBullets: hasBulletAtIndex(tab.Body, sec.EndIndex),
	}
	if !sectionReachesTabEnd(headings, sec) {
		opts.TrailingNewline = true
	} else {
		opts.LeadingNewline = needsLeadingNewline(tab.Body)
	}

	preTables := countTablesBefore(tab.Body, sec.EndIndex)
	revID, insertedLen, err := c.executeCompiledWrite(
		ctx, docID, tab.TabID, nil, compiled, sec.EndIndex, preTables,
		opts, "", doc.RevisionId, false,
	)
	if err != nil {
		return nil, err
	}
	return &WriteResult{
		DocumentID:     docID,
		TabID:          tab.TabID,
		Section:        sec.Path,
		Action:         "section_appended",
		RevisionID:     revID,
		InsertedLength: insertedLen,
	}, nil
}
