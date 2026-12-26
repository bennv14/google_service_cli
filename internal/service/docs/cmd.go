// internal/service/docs/cmd.go
package docs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/bennv14/google_service_cli/internal/gerr"
	"github.com/bennv14/google_service_cli/internal/output"
	"github.com/bennv14/google_service_cli/internal/service"
)

// testClientOpts lets unit tests point Docs/Drive clients at an httptest server.
var testClientOpts []option.ClientOption

// testEditorRunner lets CLI tests inject a fake interactive editor.
var testEditorRunner EditorRunner

type svc struct{}

// New returns the Google Docs service implementation.
func New() service.Service {
	return &svc{}
}

func (s *svc) Name() string {
	return "docs"
}

func (s *svc) Scopes() []string {
	return slices.Clone(OAuthScopes)
}

func (s *svc) Command(d *service.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "docs",
		Aliases: []string{"doc"},
		Short:   "Read and write Google Docs",
	}

	cmd.AddCommand(
		infoCmd(d),
		readCmd(d),
		exportCmd(d),
		createCmd(d),
		appendCmd(d),
		insertCmd(d),
		replaceCmd(d),
		updateCmd(d),
		clearCmd(d),
		sectionCmd(d),
		editCmd(d),
	)
	return cmd
}

// writer returns a writer configured with defaultFormat unless the user passed -o/--output explicitly.
func writer(d *service.Deps, defaultFormat string) output.Writer {
	if !d.OutputExplicit && d.NewOut != nil && defaultFormat != "" {
		return d.NewOut(defaultFormat)
	}
	return d.Out
}

func client(ctx context.Context, d *service.Deps, scope string) (*Client, error) {
	hc, err := d.NewClient(ctx, scope)
	if err != nil {
		return nil, err
	}
	return NewClient(ctx, hc, testClientOpts...)
}

func driveExporter(ctx context.Context, d *service.Deps) (*DriveExporter, error) {
	hc, err := d.NewClient(ctx, ScopeDriveReadonly)
	if err != nil {
		return nil, err
	}
	return NewDriveExporter(ctx, hc, testClientOpts...)
}

func friendlyErr(err error) error {
	return friendlyErrWithAPI(err, "Google Docs API", "https://console.cloud.google.com/apis/library/docs.googleapis.com")
}

func friendlyDriveErr(err error) error {
	return friendlyErrWithAPI(err, "Google Drive API", "https://console.cloud.google.com/apis/library/drive.googleapis.com")
}

func hasAPIReason(gErr *googleapi.Error, reason string) bool {
	for _, item := range gErr.Errors {
		if strings.EqualFold(item.Reason, reason) {
			return true
		}
	}
	return false
}

func friendlyErrWithAPI(err error, apiName, enableURL string) error {
	if err == nil {
		return nil
	}
	if gErr, ok := errors.AsType[*googleapi.Error](err); ok {
		msg := strings.ToLower(gErr.Message)
		switch gErr.Code {
		case 404:
			return fmt.Errorf("document not found (verify document ID or URL): %w", err)
		case 403:
			if strings.Contains(msg, "has not been used in project") || strings.Contains(msg, "service_disabled") {
				return fmt.Errorf("the %s is not enabled for this OAuth client's GCP project: enable it at %s then retry: %w", apiName, enableURL, err)
			}
			if hasAPIReason(gErr, "fileNotExportable") || strings.Contains(msg, "export only supports docs editors files") {
				return fmt.Errorf("file is not a Google Doc (verify the ID refers to a Google Docs document): %w", err)
			}
			fErr := gerr.Friendly(err)
			if strings.HasPrefix(fErr.Error(), "missing OAuth scopes:") {
				return fErr
			}
			return fmt.Errorf("permission denied (ensure your account has access to this document): %w", err)
		case 400:
			if strings.Contains(msg, "requiredrevisionid") || strings.Contains(msg, "revision") {
				return fmt.Errorf("document was modified concurrently (revision conflict): re-read the document or retry with --force: %w", err)
			}
			if strings.Contains(msg, "this operation is not supported for this document") ||
				hasAPIReason(gErr, "conversionUnsupported") ||
				strings.Contains(msg, "conversion is not supported") {
				return fmt.Errorf("file is not a Google Doc (verify the ID refers to a Google Docs document): %w", err)
			}
		}
	}
	return gerr.Friendly(err)
}
