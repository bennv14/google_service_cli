package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestDownloader_DownloadAttachment(t *testing.T) {
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("chat file"), 0644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))

	tmpDir := t.TempDir()

	t.Run("ChatAttachment", func(t *testing.T) {
		p := filepath.Join(tmpDir, "chat.png")
		err := dl.DownloadAttachment(context.Background(), AttachmentInfo{
			Source:       "UPLOADED_CONTENT",
			ResourceName: "res1",
		}, p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		data, _ := os.ReadFile(p)
		if string(data) != "chat file" {
			t.Errorf("content = %q, want chat file", string(data))
		}
	})

	t.Run("DriveAttachment", func(t *testing.T) {
		p := filepath.Join(tmpDir, "drive.pdf")
		err := dl.DownloadAttachment(context.Background(), AttachmentInfo{
			ContentName: "drive.pdf",
			Source:      "DRIVE_FILE",
			DriveFileID: "drv1",
		}, p)
		if err == nil || !strings.Contains(err.Error(), "gsvc drive download drv1") {
			t.Fatalf("expected gsvc drive download hint error, got: %v", err)
		}
		if _, statErr := os.Stat(p); !os.IsNotExist(statErr) {
			t.Fatalf("expected no file to be written for DRIVE_FILE attachment")
		}
	})

	t.Run("DriveAttachmentWithoutID", func(t *testing.T) {
		err := dl.DownloadAttachment(context.Background(), AttachmentInfo{
			ContentName: "drive.pdf",
			Source:      "DRIVE_FILE",
		}, filepath.Join(tmpDir, "unused.pdf"))
		if err == nil || !strings.Contains(err.Error(), "Google Drive file and cannot be downloaded via Chat Media API") {
			t.Fatalf("expected generic Drive unsupported error, got: %v", err)
		}
	})

	t.Run("UnsupportedAttachment", func(t *testing.T) {
		err := dl.DownloadAttachment(context.Background(), AttachmentInfo{
			Source: "UNSUPPORTED",
		}, "/tmp/unused")
		if err == nil || !strings.Contains(err.Error(), "no download strategy available") {
			t.Fatalf("expected no download strategy available error, got: %v", err)
		}
	})
}

func TestDownloader_DownloadAll_Success(t *testing.T) {
	tmpDir := t.TempDir()

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("content:"+resourceName), 0644)
		},
	}

	downloader := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{
			Name:         "spaces/s/messages/m/attachments/a1",
			ContentName:  "image.png",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "spaces/s/messages/m/attachments/a1",
		},
		{
			Name:         "spaces/s/messages/m/attachments/a2",
			ContentName:  "notes.txt",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "spaces/s/messages/m/attachments/a2",
		},
	}

	results, err := downloader.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll returned error: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	for i, res := range results {
		if res.Err != nil {
			t.Errorf("result[%d] had error: %v", i, res.Err)
		}
	}

	if results[0].LocalPath != filepath.Join(tmpDir, "image.png") {
		t.Errorf("result[0].LocalPath = %q, want %q", results[0].LocalPath, filepath.Join(tmpDir, "image.png"))
	}
	if results[1].LocalPath != filepath.Join(tmpDir, "notes.txt") {
		t.Errorf("result[1].LocalPath = %q, want %q", results[1].LocalPath, filepath.Join(tmpDir, "notes.txt"))
	}

	gotBytes1, _ := os.ReadFile(results[0].LocalPath)
	if string(gotBytes1) != "content:spaces/s/messages/m/attachments/a1" {
		t.Errorf("result[0] content = %q, want %q", string(gotBytes1), "content:spaces/s/messages/m/attachments/a1")
	}
	gotBytes2, _ := os.ReadFile(results[1].LocalPath)
	if string(gotBytes2) != "content:spaces/s/messages/m/attachments/a2" {
		t.Errorf("result[1] content = %q, want %q", string(gotBytes2), "content:spaces/s/messages/m/attachments/a2")
	}
}

func TestDownloader_DownloadAll_FallbackNames(t *testing.T) {
	tmpDir := t.TempDir()

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("content"), 0644)
		},
	}

	downloader := NewDownloader(NewChatMediaStrategy(chatMock))

	atts := []AttachmentInfo{
		{
			Name:         "spaces/s/messages/m/attachments/att99",
			ContentName:  "", // empty ContentName -> should use shortID(Name) = "att99"
			Source:       "UPLOADED_CONTENT",
			ResourceName: "spaces/s/messages/m/attachments/att99",
		},
		{
			Name:         "", // empty Name and empty ContentName -> should use "attachment-2"
			ContentName:  "..",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "res2",
		},
	}

	results, err := downloader.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll returned error: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	if results[0].LocalPath != filepath.Join(tmpDir, "att99") {
		t.Errorf("result[0].LocalPath = %q, want %q", results[0].LocalPath, filepath.Join(tmpDir, "att99"))
	}
	if results[1].LocalPath != filepath.Join(tmpDir, "attachment-2") {
		t.Errorf("result[1].LocalPath = %q, want %q", results[1].LocalPath, filepath.Join(tmpDir, "attachment-2"))
	}
}

func TestDownloader_DownloadAll_PathSanitization(t *testing.T) {
	tmpDir := t.TempDir()

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("safe"), 0644)
		},
	}

	downloader := NewDownloader(NewChatMediaStrategy(chatMock))

	atts := []AttachmentInfo{
		{
			Name:         "spaces/s/messages/m/attachments/a1",
			ContentName:  "../../../../etc/passwd",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "spaces/s/messages/m/attachments/a1",
		},
	}

	results, err := downloader.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll returned error: %v", err)
	}

	wantPath := filepath.Join(tmpDir, "passwd")
	if results[0].LocalPath != wantPath {
		t.Fatalf("expected path to be sanitized to %q, got %q", wantPath, results[0].LocalPath)
	}

	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("file not found at sanitized path %q: %v", wantPath, err)
	}
}

func TestDownloader_DownloadAll_CustomOut_Single(t *testing.T) {
	tmpDir := t.TempDir()
	customFile := filepath.Join(tmpDir, "my-custom-output.dat")

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("custom data"), 0644)
		},
	}

	downloader := NewDownloader(NewChatMediaStrategy(chatMock))

	atts := []AttachmentInfo{
		{
			Name:         "spaces/s/messages/m/attachments/a1",
			ContentName:  "original.dat",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "spaces/s/messages/m/attachments/a1",
		},
	}

	results, err := downloader.DownloadAll(context.Background(), atts, tmpDir, customFile)
	if err != nil {
		t.Fatalf("DownloadAll returned error: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].LocalPath != customFile {
		t.Fatalf("LocalPath = %q, want %q", results[0].LocalPath, customFile)
	}

	content, err := os.ReadFile(customFile)
	if err != nil {
		t.Fatalf("failed to read custom output file: %v", err)
	}
	if string(content) != "custom data" {
		t.Fatalf("content = %q, want %q", string(content), "custom data")
	}
}

func TestDownloader_DownloadAll_CustomOut_MultipleError(t *testing.T) {
	downloader := NewDownloader()

	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "f1.txt"},
		{Name: "a2", ContentName: "f2.txt"},
	}

	_, err := downloader.DownloadAll(context.Background(), atts, ".", "custom.txt")
	if err == nil || !strings.Contains(err.Error(), "cannot use --out when message has multiple attachments") {
		t.Fatalf("expected cannot use --out error, got: %v", err)
	}
}

func TestDownloader_DownloadAll_PartialFailure(t *testing.T) {
	tmpDir := t.TempDir()

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			if resourceName == "res-fail" {
				return errors.New("failed to fetch stream")
			}
			return os.WriteFile(targetPath, []byte("ok content"), 0644)
		},
	}

	downloader := NewDownloader(NewChatMediaStrategy(chatMock))

	atts := []AttachmentInfo{
		{
			Name:         "a1",
			ContentName:  "ok.txt",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "res-ok",
		},
		{
			Name:         "a2",
			ContentName:  "bad.txt",
			Source:       "UPLOADED_CONTENT",
			ResourceName: "res-fail",
		},
		{
			Name:        "a3",
			ContentName: "report.pdf",
			Source:      "DRIVE_FILE",
			DriveFileID: "drive-id-456",
		},
	}

	results, err := downloader.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll should return results list even if individual downloads fail, got err: %v", err)
	}

	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("expected result[0] to succeed, got error: %v", results[0].Err)
	}
	if results[1].Err == nil {
		t.Errorf("expected result[1] to fail, got nil error")
	}
	if results[2].Err == nil || !strings.Contains(results[2].Err.Error(), "gsvc drive download drive-id-456") {
		t.Errorf("expected result[2] to fail with gsvc drive download hint, got: %v", results[2].Err)
	}
}

func TestDownloader_DownloadAll_DeduplicatesDuplicateFilenames(t *testing.T) {
	tmpDir := t.TempDir()
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("data:"+resourceName), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "image.png", Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
		{Name: "a2", ContentName: "image.png", Source: "UPLOADED_CONTENT", ResourceName: "res-2"},
		{Name: "a3", ContentName: "image.png", Source: "UPLOADED_CONTENT", ResourceName: "res-3"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	wantPaths := []string{
		filepath.Join(tmpDir, "image.png"),
		filepath.Join(tmpDir, "image-2.png"),
		filepath.Join(tmpDir, "image-3.png"),
	}
	for i, want := range wantPaths {
		if results[i].Err != nil {
			t.Fatalf("result[%d] error: %v", i, results[i].Err)
		}
		if results[i].LocalPath != want {
			t.Errorf("result[%d].LocalPath = %q, want %q", i, results[i].LocalPath, want)
		}
		got, err := os.ReadFile(want)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", want, err)
		}
		if string(got) != "data:"+atts[i].ResourceName {
			t.Errorf("%q content = %q, want %q", want, string(got), "data:"+atts[i].ResourceName)
		}
	}
}

func TestDownloader_DownloadAll_CustomOutCreatesParentDir(t *testing.T) {
	tmpDir := t.TempDir()
	unusedOutDir := filepath.Join(tmpDir, "should-not-be-created")
	customFile := filepath.Join(tmpDir, "nested", "dir", "invoice.pdf")

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("pdf bytes"), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "orig.pdf", Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, unusedOutDir, customFile)
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("unexpected results: %+v", results)
	}
	if _, err := os.Stat(customFile); err != nil {
		t.Fatalf("expected %q to exist: %v", customFile, err)
	}
	if _, err := os.Stat(unusedOutDir); !os.IsNotExist(err) {
		t.Errorf("expected unused outDir %q not to be created when --out is set", unusedOutDir)
	}
}

func TestDownloader_DownloadAll_SanitizesBackslashesAndFallbackName(t *testing.T) {
	tmpDir := t.TempDir()
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("safe"), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: `..\..\evil.txt`, Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
		{Name: `spaces/s/messages/m/attachments/..\escaped.bin`, ContentName: "", Source: "UPLOADED_CONTENT", ResourceName: "res-2"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	if results[0].LocalPath != filepath.Join(tmpDir, "evil.txt") {
		t.Errorf("result[0].LocalPath = %q, want %q", results[0].LocalPath, filepath.Join(tmpDir, "evil.txt"))
	}
	if results[1].LocalPath != filepath.Join(tmpDir, "escaped.bin") {
		t.Errorf("result[1].LocalPath = %q, want %q", results[1].LocalPath, filepath.Join(tmpDir, "escaped.bin"))
	}
}

func TestSanitizeAttachmentNameStripsControlAndNULBytes(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"\x1b]52;c;YWJj\x1b\\evil.txt", "evil.txt"},
		{"\x1b]52;c;YWJj\x07", ""},
		{"report\x00.pdf", "report.pdf"},
		{"doc\x1b[31m\r\n.txt", "doc .txt"},
		{"..\\..\\bar\x1b[31m.png", "bar.png"},
		{"\x00\x07\r\n\t ", ""},
	}
	for _, c := range cases {
		got := sanitizeAttachmentName(c.raw)
		if got != c.want {
			t.Errorf("sanitizeAttachmentName(%q) = %q, want %q", c.raw, got, c.want)
		}
		if strings.ContainsAny(got, "\x1b\x07\x00\r\n\t") {
			t.Errorf("sanitizeAttachmentName(%q) still contains control chars: %q", c.raw, got)
		}
	}
}

func TestDownloadAttachmentSanitizesDriveFileIDInError(t *testing.T) {
	dl := NewDownloader()
	err := dl.DownloadAttachment(context.Background(), AttachmentInfo{
		ContentName: "deck\x1b[31m.pdf",
		Source:      "DRIVE_FILE",
		DriveFileID: "drv123\x1b]52;c;YWJj\x07",
	}, "out.pdf")
	if err == nil {
		t.Fatal("expected error for DRIVE_FILE attachment")
	}
	if strings.ContainsAny(err.Error(), "\x1b\x07") || strings.Contains(err.Error(), "52;c;") {
		t.Fatalf("DriveFileID error leaked escape sequence: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "gsvc drive download drv123") {
		t.Fatalf("error = %q, want sanitized drive ID hint", err.Error())
	}
}

func TestDownloader_DownloadAll_AbortsOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmpDir := t.TempDir()
	calls := 0
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			calls++
			cancel()
			return context.Canceled
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "f1.txt", Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
		{Name: "a2", ContentName: "f2.txt", Source: "UPLOADED_CONTENT", ResourceName: "res-2"},
		{Name: "a3", ContentName: "f3.txt", Source: "UPLOADED_CONTENT", ResourceName: "res-3"},
	}

	_, err := dl.DownloadAll(ctx, atts, tmpDir, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DownloadAll err = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("download called %d times, want 1 (must stop after cancellation)", calls)
	}
}

func TestSanitizeAttachmentNameStripsLeadingDots(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{".env", "env"},
		{"..hidden", "hidden"},
		{"...", ""},
		{"dir/.gitignore", "gitignore"},
		{`..\..\.zshrc`, "zshrc"},
		{"...report.pdf", "report.pdf"},
	}
	for _, c := range cases {
		if got := sanitizeAttachmentName(c.raw); got != c.want {
			t.Errorf("sanitizeAttachmentName(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestDownloader_DownloadAll_DoesNotOverwriteExistingFilesOnDisk(t *testing.T) {
	tmpDir := t.TempDir()
	existing := filepath.Join(tmpDir, "report.pdf")
	if err := os.WriteFile(existing, []byte("original-local-file"), 0o644); err != nil {
		t.Fatal(err)
	}

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("remote:"+resourceName), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "report.pdf", Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
		{Name: "a2", ContentName: "report.pdf", Source: "UPLOADED_CONTENT", ResourceName: "res-2"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	if len(results) != 2 || results[0].Err != nil || results[1].Err != nil {
		t.Fatalf("unexpected results: %+v", results)
	}

	origBytes, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(origBytes) != "original-local-file" {
		t.Fatalf("pre-existing %q was overwritten: got %q", existing, string(origBytes))
	}

	wantPaths := []string{
		filepath.Join(tmpDir, "report-2.pdf"),
		filepath.Join(tmpDir, "report-3.pdf"),
	}
	for i, want := range wantPaths {
		if results[i].LocalPath != want {
			t.Errorf("results[%d].LocalPath = %q, want %q", i, results[i].LocalPath, want)
		}
		got, err := os.ReadFile(want)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", want, err)
		}
		if string(got) != "remote:"+atts[i].ResourceName {
			t.Errorf("%q content = %q", want, string(got))
		}
	}
}

func TestDownloader_DownloadAll_DotfilesDoNotClobberOrCreateLeadingHyphen(t *testing.T) {
	tmpDir := t.TempDir()
	dotEnv := filepath.Join(tmpDir, ".env")
	if err := os.WriteFile(dotEnv, []byte("SECRET=1"), 0o644); err != nil {
		t.Fatal(err)
	}

	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			return os.WriteFile(targetPath, []byte("remote:"+resourceName), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: ".env", Source: "UPLOADED_CONTENT", ResourceName: "res-1"},
		{Name: "a2", ContentName: ".env", Source: "UPLOADED_CONTENT", ResourceName: "res-2"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	for i, r := range results {
		base := filepath.Base(r.LocalPath)
		if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "-") {
			t.Errorf("results[%d] generated unsafe filename %q", i, base)
		}
	}
	gotDotEnv, err := os.ReadFile(dotEnv)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDotEnv) != "SECRET=1" {
		t.Fatalf(".env was overwritten: got %q", string(gotDotEnv))
	}
}

func TestReserveUniqueFilenameEmptyStemDoesNotStartWithHyphen(t *testing.T) {
	tmpDir := t.TempDir()
	used := map[string]bool{".env": true}
	got, fullPath, err := reserveUniqueFilename(tmpDir, ".env", used)
	if err != nil {
		t.Fatalf("reserveUniqueFilename(.env) error: %v", err)
	}
	if got != ".env-2" {
		t.Fatalf("reserveUniqueFilename(.env) = %q, want .env-2", got)
	}
	if fullPath != filepath.Join(tmpDir, ".env-2") {
		t.Fatalf("fullPath = %q, want %q", fullPath, filepath.Join(tmpDir, ".env-2"))
	}
}

func TestSanitizeAttachmentNameHardensBidiWindowsReservedTrailingDotsAndLength(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"invoice\u202egnp.exe", "invoicegnp.exe"},
		{"report.pdf...", "report.pdf"},
		{"notes.txt   ", "notes.txt"},
		{"CON", "_CON"},
		{"CON .txt", "_CON .txt"},
		{"NUL  .pdf", "_NUL  .pdf"},
		{"nul.pdf", "_nul.pdf"},
		{"Com1.txt", "_Com1.txt"},
		{"LPT9", "_LPT9"},
		{"aux.tar.gz", "_aux.tar.gz"},
		{"console.log", "console.log"},
		{"report.pdf:stream", "report.pdf_stream"},
		{"CON:stream", "CON_stream"},
		{"CON.txt:ads", "_CON.txt_ads"},
		{`a<b>c|d?e*f"g.txt`, "a_b_c_d_e_f_g.txt"},
	}
	for _, c := range cases {
		if got := sanitizeAttachmentName(c.raw); got != c.want {
			t.Errorf("sanitizeAttachmentName(%q) = %q, want %q", c.raw, got, c.want)
		}
	}

	// Overlong ASCII filename preserves extension and stays <= 200 bytes.
	longASCII := strings.Repeat("a", 300) + ".pdf"
	gotASCII := sanitizeAttachmentName(longASCII)
	if len(gotASCII) > 200 || !strings.HasSuffix(gotASCII, ".pdf") {
		t.Fatalf("sanitizeAttachmentName(300*'a'+.pdf) len=%d val=%q, want len<=200 with .pdf suffix", len(gotASCII), gotASCII)
	}

	// Overlong multi-byte UTF-8 filename truncates on a valid UTF-8 boundary.
	longUTF8 := strings.Repeat("é", 150) + ".pdf" // 300+ bytes
	gotUTF8 := sanitizeAttachmentName(longUTF8)
	if len(gotUTF8) > 200 || !utf8.ValidString(gotUTF8) || !strings.HasSuffix(gotUTF8, ".pdf") {
		t.Fatalf("sanitizeAttachmentName(utf8) len=%d valid=%v val=%q", len(gotUTF8), utf8.ValidString(gotUTF8), gotUTF8)
	}
}

func TestDownloader_DownloadAll_ConcurrentDoesNotOverwrite(t *testing.T) {
	tmpDir := t.TempDir()

	// Barrier forces both concurrent downloads to be in-flight before writing,
	// reproducing the TOCTOU overwrite race between Lstat and os.Rename.
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})

	makeDownloader := func(payload string) *Downloader {
		cl := &mockChatMediaClient{
			downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
				arrived <- struct{}{}
				<-release
				// Mimic Client.DownloadMedia: write temp file and os.Rename onto targetPath.
				tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".tmp-*")
				if err != nil {
					return err
				}
				tmpPath := tmp.Name()
				if _, err := tmp.WriteString(payload); err != nil {
					_ = tmp.Close()
					_ = os.Remove(tmpPath)
					return err
				}
				if err := tmp.Close(); err != nil {
					_ = os.Remove(tmpPath)
					return err
				}
				return os.Rename(tmpPath, targetPath)
			},
		}
		return NewDownloader(NewChatMediaStrategy(cl))
	}

	att := []AttachmentInfo{{
		Name:         "a1",
		ContentName:  "report.pdf",
		Source:       "UPLOADED_CONTENT",
		ResourceName: "res-1",
	}}

	var wg sync.WaitGroup
	var res1, res2 []DownloadResult
	var err1, err2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		res1, err1 = makeDownloader("first-payload").DownloadAll(context.Background(), att, tmpDir, "")
	}()
	go func() {
		defer wg.Done()
		res2, err2 = makeDownloader("second-payload").DownloadAll(context.Background(), att, tmpDir, "")
	}()

	<-arrived
	<-arrived
	close(release)
	wg.Wait()

	if err1 != nil || err2 != nil {
		t.Fatalf("errors: err1=%v err2=%v", err1, err2)
	}
	if len(res1) != 1 || len(res2) != 1 || res1[0].Err != nil || res2[0].Err != nil {
		t.Fatalf("results: res1=%+v res2=%+v", res1, res2)
	}
	if res1[0].LocalPath == res2[0].LocalPath {
		t.Fatalf("concurrent downloads targeted the same path %q (TOCTOU clobber)", res1[0].LocalPath)
	}
	b1, err := os.ReadFile(res1[0].LocalPath)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := os.ReadFile(res2[0].LocalPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b1) != "first-payload" || string(b2) != "second-payload" {
		t.Fatalf("payloads = (%q, %q), want (first-payload, second-payload)", string(b1), string(b2))
	}
}

func TestDownloader_DownloadAll_FailedAttachmentDoesNotLeaveFileOrConsumeName(t *testing.T) {
	tmpDir := t.TempDir()
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			if resourceName == "res-fail" {
				return errors.New("network drop")
			}
			return os.WriteFile(targetPath, []byte("ok:"+resourceName), 0o644)
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{
		{Name: "a1", ContentName: "report.pdf", Source: "DRIVE_FILE", DriveFileID: "drv1"},
		{Name: "a2", ContentName: "report.pdf", Source: "UPLOADED_CONTENT", ResourceName: "res-fail"},
		{Name: "a3", ContentName: "report.pdf", Source: "UPLOADED_CONTENT", ResourceName: "res-ok"},
	}

	results, err := dl.DownloadAll(context.Background(), atts, tmpDir, "")
	if err != nil {
		t.Fatalf("DownloadAll error: %v", err)
	}
	if results[0].Err == nil || results[1].Err == nil || results[2].Err != nil {
		t.Fatalf("unexpected result errors: %+v", results)
	}
	wantPath := filepath.Join(tmpDir, "report.pdf")
	if results[2].LocalPath != wantPath {
		t.Fatalf("results[2].LocalPath = %q, want %q (failed attachments must not claim filename)", results[2].LocalPath, wantPath)
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "report.pdf" {
		t.Fatalf("tmpDir entries = %v, want only report.pdf", entries)
	}
}

func TestDownloader_DownloadAll_RejectsExistingDirectoryAsCustomOut(t *testing.T) {
	existingDir := t.TempDir()
	called := false
	chatMock := &mockChatMediaClient{
		downloadFunc: func(ctx context.Context, resourceName, targetPath string) error {
			called = true
			return nil
		},
	}

	dl := NewDownloader(NewChatMediaStrategy(chatMock))
	atts := []AttachmentInfo{{
		Name:         "a1",
		ContentName:  "report.pdf",
		Source:       "UPLOADED_CONTENT",
		ResourceName: "res-1",
	}}

	_, err := dl.DownloadAll(context.Background(), atts, "", existingDir)
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("DownloadAll(--out existingDir) err = %v, want directory error", err)
	}
	if called {
		t.Fatal("DownloadMedia must not be called when --out points to an existing directory")
	}
}
