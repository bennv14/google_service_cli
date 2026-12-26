package chat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DownloadResult records the outcome of downloading one attachment.
type DownloadResult struct {
	Attachment AttachmentInfo
	LocalPath  string
	Err        error
}

// Downloader centralizes attachment downloading by dispatching to the first matching DownloadStrategy.
type Downloader struct {
	strategies []DownloadStrategy
}

// NewDownloader creates a Downloader with the given download strategies.
func NewDownloader(strategies ...DownloadStrategy) *Downloader {
	var valid []DownloadStrategy
	for _, s := range strategies {
		if s != nil {
			valid = append(valid, s)
		}
	}
	return &Downloader{
		strategies: valid,
	}
}

// RegisterStrategy adds a new DownloadStrategy to the Downloader.
func (d *Downloader) RegisterStrategy(s DownloadStrategy) {
	if s != nil {
		d.strategies = append(d.strategies, s)
	}
}

// DownloadAttachment finds the first strategy that can handle att and executes the download.
func (d *Downloader) DownloadAttachment(ctx context.Context, att AttachmentInfo, targetPath string) error {
	for _, s := range d.strategies {
		if s != nil && s.CanHandle(att) {
			return s.Download(ctx, att, targetPath)
		}
	}
	if att.Source == "DRIVE_FILE" || att.DriveFileID != "" {
		if att.DriveFileID != "" {
			return fmt.Errorf("attachment %q is a Google Drive file (%s); download it with: gsvc drive download %s", att.ContentName, att.DriveFileID, att.DriveFileID)
		}
		return fmt.Errorf("attachment %q is a Google Drive file and cannot be downloaded via Chat Media API", att.ContentName)
	}
	return fmt.Errorf("no download strategy available for attachment %q (source: %q)", att.ContentName, att.Source)
}

// DownloadAll downloads all attachments to outDir (or customOut if a single attachment).
func (d *Downloader) DownloadAll(ctx context.Context, attachments []AttachmentInfo, outDir, customOut string) ([]DownloadResult, error) {
	if customOut != "" && len(attachments) > 1 {
		return nil, fmt.Errorf("cannot use --out when message has multiple attachments; use --output-dir instead")
	}

	if customOut != "" {
		parent := filepath.Dir(customOut)
		if parent != "" && parent != "." {
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return nil, fmt.Errorf("failed to create output directory %q: %w", parent, err)
			}
		}
	} else {
		if outDir == "" {
			outDir = "."
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create output directory %q: %w", outDir, err)
		}
	}

	usedNames := make(map[string]bool, len(attachments))
	results := make([]DownloadResult, 0, len(attachments))
	for i, att := range attachments {
		targetPath := customOut
		if targetPath == "" {
			name := sanitizeAttachmentName(att.ContentName)
			if name == "" {
				name = sanitizeAttachmentName(shortID(att.Name))
			}
			if name == "" {
				name = fmt.Sprintf("attachment-%d", i+1)
			}
			name = deduplicateFilename(name, usedNames)
			targetPath = filepath.Join(outDir, name)
			if rel, err := filepath.Rel(outDir, targetPath); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				name = deduplicateFilename(fmt.Sprintf("attachment-%d", i+1), usedNames)
				targetPath = filepath.Join(outDir, name)
			}
		}

		res := DownloadResult{
			Attachment: att,
			LocalPath:  targetPath,
			Err:        d.DownloadAttachment(ctx, att, targetPath),
		}

		results = append(results, res)
	}

	return results, nil
}

// sanitizeAttachmentName neutralizes path traversal across both POSIX and
// Windows path separators, returning "" if nothing safe remains.
func sanitizeAttachmentName(raw string) string {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	name := filepath.Base(filepath.Clean(normalized))
	if name == "" || name == "." || name == ".." || name == "/" || name == "\\" {
		return ""
	}
	return name
}

// deduplicateFilename ensures repeated attachment filenames in the same batch
// (e.g. multiple pasted "image.png" screenshots) get unique names instead of
// silently overwriting each other.
func deduplicateFilename(name string, used map[string]bool) string {
	key := strings.ToLower(name)
	if !used[key] {
		used[key] = true
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d%s", stem, n, ext)
		ck := strings.ToLower(candidate)
		if !used[ck] {
			used[ck] = true
			return candidate
		}
	}
}
