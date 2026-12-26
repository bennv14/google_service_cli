package chat

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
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
			driveID := sanitizeInline(att.DriveFileID)
			return fmt.Errorf("attachment %q is a Google Drive file (%s); download it with: gsvc drive download %s", sanitizeInline(att.ContentName), driveID, driveID)
		}
		return fmt.Errorf("attachment %q is a Google Drive file and cannot be downloaded via Chat Media API", sanitizeInline(att.ContentName))
	}
	return fmt.Errorf("no download strategy available for attachment %q (source: %q)", sanitizeInline(att.ContentName), sanitizeInline(att.Source))
}

func (d *Downloader) hasStrategy(att AttachmentInfo) bool {
	for _, s := range d.strategies {
		if s != nil && s.CanHandle(att) {
			return true
		}
	}
	return false
}

// DownloadAll downloads all attachments to outDir (or customOut if a single attachment).
func (d *Downloader) DownloadAll(ctx context.Context, attachments []AttachmentInfo, outDir, customOut string) ([]DownloadResult, error) {
	if customOut != "" && len(attachments) > 1 {
		return nil, fmt.Errorf("cannot use --out when message has multiple attachments; use --output-dir instead")
	}

	if customOut != "" {
		if info, err := os.Stat(customOut); err == nil && info.IsDir() {
			return nil, fmt.Errorf("output path %q is a directory; use --output-dir instead", customOut)
		}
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
		if err := ctx.Err(); err != nil {
			return results, err
		}
		targetPath := customOut
		var reservedName string
		if targetPath == "" {
			name := sanitizeAttachmentName(att.ContentName)
			if name == "" {
				name = sanitizeAttachmentName(shortID(att.Name))
			}
			if name == "" {
				name = fmt.Sprintf("attachment-%d", i+1)
			}
			probePath := filepath.Join(outDir, name)
			if rel, err := filepath.Rel(outDir, probePath); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				name = fmt.Sprintf("attachment-%d", i+1)
			}

			if d.hasStrategy(att) {
				var err error
				reservedName, targetPath, err = reserveUniqueFilename(outDir, name, usedNames)
				if err != nil {
					results = append(results, DownloadResult{
						Attachment: att,
						LocalPath:  filepath.Join(outDir, name),
						Err:        err,
					})
					continue
				}
			} else {
				targetPath = filepath.Join(outDir, name)
			}
		}

		err := d.DownloadAttachment(ctx, att, targetPath)
		if err != nil && reservedName != "" {
			_ = os.Remove(targetPath)
			delete(usedNames, strings.ToLower(reservedName))
		}
		if err != nil && (isContextErr(err) || ctx.Err() != nil) {
			if ctx.Err() != nil {
				return results, ctx.Err()
			}
			return results, err
		}
		res := DownloadResult{
			Attachment: att,
			LocalPath:  targetPath,
			Err:        err,
		}

		results = append(results, res)
	}

	return results, nil
}

// maxAttachmentNameBytes leaves room below the 255-byte NAME_MAX limit for
// deduplication suffixes (e.g. "-2") and temporary filenames.
const maxAttachmentNameBytes = 200

// sanitizeAttachmentName strips terminal escape, control, and Unicode BiDi
// characters, removes leading/trailing dots and spaces, neutralizes path
// traversal across both POSIX and Windows path separators, prefixes Windows
// reserved device names, and caps length below filesystem limits.
func sanitizeAttachmentName(raw string) string {
	cleaned := sanitizeInline(raw)
	normalized := strings.ReplaceAll(cleaned, "\\", "/")
	name := strings.TrimSpace(filepath.Base(filepath.Clean(normalized)))
	name = replaceWindowsIllegalChars(name)
	name = strings.TrimSpace(strings.TrimLeft(name, ". "))
	name = strings.TrimSpace(strings.TrimRight(name, ". "))
	if name == "" || name == "." || name == ".." || name == "/" || name == "\\" {
		return ""
	}
	stem := name
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		stem = strings.TrimRight(name[:dot], " ")
	}
	if isWindowsReservedName(stem) {
		name = "_" + name
	}
	name = truncateFilenameBytes(name, maxAttachmentNameBytes)
	name = strings.TrimSpace(strings.TrimRight(name, ". "))
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return name
}

func replaceWindowsIllegalChars(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ':', '<', '>', '"', '|', '?', '*':
			return '_'
		default:
			return r
		}
	}, name)
}

func isWindowsReservedName(stem string) bool {
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

func truncateFilenameBytes(name string, maxBytes int) string {
	if len(name) <= maxBytes {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" || len(ext) > 32 || len(ext) >= maxBytes {
		return truncateUTF8Bytes(name, maxBytes)
	}
	return truncateUTF8Bytes(stem, maxBytes-len(ext)) + ext
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		end = i
	}
	if end == 0 && len(s) > 0 {
		_, size := utf8.DecodeRuneInString(s)
		if size <= maxBytes {
			return s[:size]
		}
		return ""
	}
	return s[:end]
}

func splitStemExt(name string) (stem, ext string) {
	ext = filepath.Ext(name)
	stem = strings.TrimSuffix(name, ext)
	if stem == "" {
		return name, ""
	}
	return stem, ext
}

// reserveUniqueFilename atomically creates an exclusive placeholder file in
// outDir using O_CREATE|O_EXCL so concurrent downloads cannot overwrite each
// other or pre-existing files on disk.
func reserveUniqueFilename(outDir, name string, used map[string]bool) (string, string, error) {
	stem, ext := splitStemExt(name)
	for n := 1; ; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d%s", stem, n, ext)
		}
		key := strings.ToLower(candidate)
		if used[key] {
			continue
		}
		fullPath := filepath.Join(outDir, candidate)
		f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", "", fmt.Errorf("failed to reserve output file %q: %w", fullPath, err)
		}
		_ = f.Close()
		used[key] = true
		return candidate, fullPath, nil
	}
}
