// Package gerr maps Google API errors to friendly, actionable messages.
package gerr

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/api/googleapi"
)

// Friendly rewrites common googleapi.Error codes; other errors pass through.
func Friendly(err error) error {
	if err == nil {
		return nil
	}
	if ge, ok := errors.AsType[*googleapi.Error](err); ok {
		switch {
		case ge.Code == 403 && apiNotEnabled(ge):
			return fmt.Errorf("%s: %w", disabledAPIMessage(ge), err)
		case (ge.Code == 401 || ge.Code == 403) && insufficientScope(ge):
			return fmt.Errorf("missing OAuth scopes: run 'gsvc auth login' again to grant the new permissions: %w", err)
		case ge.Code == 401 || ge.Code == 403:
			return fmt.Errorf("permission denied (check auth/scopes): %w", err)
		case ge.Code == 404:
			return fmt.Errorf("not found: %w", err)
		case ge.Code == 429:
			return fmt.Errorf("rate limited, please try again shortly: %w", err)
		case ge.Code >= 500:
			return fmt.Errorf("Google server error, please try again: %w", err)
		}
	}
	return err
}

// IsAPINotEnabled reports whether err is a 403 Google API error caused by the
// service being disabled in the OAuth client's GCP project.
func IsAPINotEnabled(err error) bool {
	ge, ok := errors.AsType[*googleapi.Error](err)
	return ok && ge.Code == 403 && apiNotEnabled(ge)
}

// IsInsufficientScope reports whether err is a 401/403 Google API error caused
// by the OAuth token lacking required scopes.
func IsInsufficientScope(err error) bool {
	ge, ok := errors.AsType[*googleapi.Error](err)
	return ok && (ge.Code == 401 || ge.Code == 403) && insufficientScope(ge)
}

// insufficientScope reports whether a 401/403 was caused by the access token
// lacking a scope rather than by the account lacking permission.
func insufficientScope(ge *googleapi.Error) bool {
	if strings.Contains(ge.Message, "insufficient authentication scopes") {
		return true
	}
	for _, e := range ge.Errors {
		if e.Reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" || e.Reason == "insufficientPermissions" {
			return true
		}
	}
	for _, reason := range detailReasons(ge) {
		if reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" {
			return true
		}
	}
	return false
}

// apiNotEnabled reports whether a 403 means the API itself is switched off in
// the OAuth client's GCP project.
func apiNotEnabled(ge *googleapi.Error) bool {
	if strings.Contains(ge.Message, "has not been used in project") ||
		strings.Contains(ge.Message, "SERVICE_DISABLED") {
		return true
	}
	for _, e := range ge.Errors {
		if e.Reason == "accessNotConfigured" || e.Reason == "SERVICE_DISABLED" {
			return true
		}
	}
	for _, reason := range detailReasons(ge) {
		if reason == "SERVICE_DISABLED" {
			return true
		}
	}
	return false
}

func detailReasons(ge *googleapi.Error) []string {
	var reasons []string
	for _, d := range ge.Details {
		m, ok := d.(map[string]any)
		if !ok {
			continue
		}
		if reason, ok := m["reason"].(string); ok && reason != "" {
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

func detailService(ge *googleapi.Error) string {
	var fallback string
	for _, d := range ge.Details {
		m, ok := d.(map[string]any)
		if !ok {
			continue
		}
		meta, ok := m["metadata"].(map[string]any)
		if !ok {
			continue
		}
		svc, ok := meta["service"].(string)
		if !ok || svc == "" {
			continue
		}
		if reason, _ := m["reason"].(string); reason == "SERVICE_DISABLED" {
			return svc
		}
		if fallback == "" {
			fallback = svc
		}
	}
	return fallback
}

// disabledAPIMessage identifies which Google API is disabled from the error
// message or ErrorInfo metadata so the remediation link matches the actual
// service that failed.
func disabledAPIMessage(ge *googleapi.Error) string {
	haystack := strings.ToLower(ge.Message + " " + detailService(ge))
	apis := []struct {
		needles []string
		name    string
		service string
	}{
		{[]string{"people api", "people.googleapis.com"}, "People API", "people.googleapis.com"},
		{[]string{"google chat api", "chat.googleapis.com"}, "Google Chat API", "chat.googleapis.com"},
		{[]string{"google drive api", "drive.googleapis.com"}, "Google Drive API", "drive.googleapis.com"},
		{[]string{"google sheets api", "sheets.googleapis.com"}, "Google Sheets API", "sheets.googleapis.com"},
		{[]string{"google docs api", "docs.googleapis.com"}, "Google Docs API", "docs.googleapis.com"},
	}
	for _, a := range apis {
		for _, needle := range a.needles {
			if strings.Contains(haystack, needle) {
				return fmt.Sprintf("the %s is not enabled for this OAuth client's GCP project: "+
					"enable it at https://console.cloud.google.com/apis/library/%s then retry",
					a.name, a.service)
			}
		}
	}
	return "a required Google API is not enabled for this OAuth client's GCP project: " +
		"enable it in Google Cloud Console (https://console.cloud.google.com/apis/library) then retry"
}
