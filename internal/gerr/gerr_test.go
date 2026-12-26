package gerr

import (
	"errors"
	"testing"

	"google.golang.org/api/googleapi"
)

func TestFriendly(t *testing.T) {
	tests := []struct {
		name    string
		input   error
		wantErr string
	}{
		{
			name:    "nil error",
			input:   nil,
			wantErr: "",
		},
		{
			name:    "non googleapi error",
			input:   errors.New("custom error"),
			wantErr: "custom error",
		},
		{
			name:    "401 unauthorized",
			input:   &googleapi.Error{Code: 401, Message: "Unauthorized"},
			wantErr: "permission denied (check auth/scopes): googleapi: Error 401: Unauthorized",
		},
		{
			name:    "403 forbidden",
			input:   &googleapi.Error{Code: 403, Message: "Forbidden"},
			wantErr: "permission denied (check auth/scopes): googleapi: Error 403: Forbidden",
		},
		{
			name:    "404 not found",
			input:   &googleapi.Error{Code: 404, Message: "File not found"},
			wantErr: "not found: googleapi: Error 404: File not found",
		},
		{
			name:    "429 rate limit",
			input:   &googleapi.Error{Code: 429, Message: "User Rate Limit Exceeded"},
			wantErr: "rate limited, please try again shortly: googleapi: Error 429: User Rate Limit Exceeded",
		},
		{
			name:    "500 server error",
			input:   &googleapi.Error{Code: 500, Message: "Internal Error"},
			wantErr: "Google server error, please try again: googleapi: Error 500: Internal Error",
		},
		{
			name:    "400 bad request unmapped",
			input:   &googleapi.Error{Code: 400, Message: "Bad Request"},
			wantErr: "googleapi: Error 400: Bad Request",
		},
		{
			name: "403 insufficient scopes",
			input: &googleapi.Error{
				Code:    403,
				Message: "Request had insufficient authentication scopes.",
			},
			wantErr: "missing OAuth scopes: run 'gsvc auth login' again to grant the new permissions: googleapi: Error 403: Request had insufficient authentication scopes.",
		},
		{
			name: "403 scope reason on a detail",
			input: &googleapi.Error{
				Code:    403,
				Message: "Permission denied.",
				Errors:  []googleapi.ErrorItem{{Reason: "ACCESS_TOKEN_SCOPE_INSUFFICIENT"}},
			},
			wantErr: "missing OAuth scopes: run 'gsvc auth login' again to grant the new permissions: googleapi: Error 403: Permission denied.\nMore details:\nReason: ACCESS_TOKEN_SCOPE_INSUFFICIENT, Message: \n",
		},
		{
			name: "403 chat api not enabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "Google Chat API has not been used in project 12345 before or it is disabled.",
			},
			wantErr: "the Google Chat API is not enabled for this OAuth client's GCP project: enable it at https://console.cloud.google.com/apis/library/chat.googleapis.com then retry: googleapi: Error 403: Google Chat API has not been used in project 12345 before or it is disabled.",
		},
		{
			name: "403 people api not enabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "People API has not been used in project 12345 before or it is disabled.",
			},
			wantErr: "the People API is not enabled for this OAuth client's GCP project: enable it at https://console.cloud.google.com/apis/library/people.googleapis.com then retry: googleapi: Error 403: People API has not been used in project 12345 before or it is disabled.",
		},
		{
			name: "403 drive api not enabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "Google Drive API has not been used in project 12345 before or it is disabled.",
			},
			wantErr: "the Google Drive API is not enabled for this OAuth client's GCP project: enable it at https://console.cloud.google.com/apis/library/drive.googleapis.com then retry: googleapi: Error 403: Google Drive API has not been used in project 12345 before or it is disabled.",
		},
		{
			name: "403 sheets api not enabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "Google Sheets API has not been used in project 12345 before or it is disabled.",
			},
			wantErr: "the Google Sheets API is not enabled for this OAuth client's GCP project: enable it at https://console.cloud.google.com/apis/library/sheets.googleapis.com then retry: googleapi: Error 403: Google Sheets API has not been used in project 12345 before or it is disabled.",
		},
		{
			name: "403 docs api not enabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "Google Docs API has not been used in project 12345 before or it is disabled.",
			},
			wantErr: "the Google Docs API is not enabled for this OAuth client's GCP project: enable it at https://console.cloud.google.com/apis/library/docs.googleapis.com then retry: googleapi: Error 403: Google Docs API has not been used in project 12345 before or it is disabled.",
		},
		{
			name: "403 unknown api service disabled",
			input: &googleapi.Error{
				Code:    403,
				Message: "SERVICE_DISABLED",
			},
			wantErr: "a required Google API is not enabled for this OAuth client's GCP project: enable it in Google Cloud Console (https://console.cloud.google.com/apis/library) then retry: googleapi: Error 403: SERVICE_DISABLED",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Friendly(tt.input)
			if tt.wantErr == "" {
				if got != nil {
					t.Errorf("Friendly() = %v, want nil", got)
				}
			} else {
				if got == nil || got.Error() != tt.wantErr {
					t.Errorf("Friendly() = %v, want %v", got, tt.wantErr)
				}
			}
		})
	}
}
