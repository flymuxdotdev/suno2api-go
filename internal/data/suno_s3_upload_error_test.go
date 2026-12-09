package data

import (
	"encoding/json"
	"net/http"
	"testing"
)

// S3 refusing the file (400, 413) is about what was sent, which every
// account would be refused the same: it is the client's error, not a fault
// to fail over and cool accounts down for. Transient S3 400 errors (such as
// RequestTimeout on a slow proxy), 403 signature/policy failures, and 5xx
// stay the upstream's so callers retry or fail over.
func TestS3UploadRefusalIsTheClients(t *testing.T) {
	for _, c := range []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantCode   string
	}{
		{"400 generic", http.StatusBadRequest, "<Error/>", http.StatusBadRequest, "upload_rejected"},
		{"400 EntityTooLarge", http.StatusBadRequest, "<Error><Code>EntityTooLarge</Code></Error>", http.StatusBadRequest, "upload_rejected"},
		{"400 RequestTimeout", http.StatusBadRequest, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>RequestTimeout</Code><Message>Your socket connection to the server was not read from or written to within the timeout period.</Message></Error>`, http.StatusBadGateway, "upload_failed"},
		{"400 IncompleteBody", http.StatusBadRequest, "<Error><Code>IncompleteBody</Code></Error>", http.StatusBadGateway, "upload_failed"},
		{"400 BadDigest", http.StatusBadRequest, "<Error><Code>BadDigest</Code></Error>", http.StatusBadGateway, "upload_failed"},
		{"400 ExpiredToken", http.StatusBadRequest, "<Error><Code>ExpiredToken</Code></Error>", http.StatusBadGateway, "upload_failed"},
		{"413", http.StatusRequestEntityTooLarge, "<Error/>", http.StatusBadRequest, "upload_rejected"},
		{"403", http.StatusForbidden, "<Error/>", http.StatusBadGateway, "upload_failed"},
		{"429", http.StatusTooManyRequests, "<Error/>", http.StatusBadGateway, "upload_failed"},
		{"503", http.StatusServiceUnavailable, "<Error/>", http.StatusBadGateway, "upload_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			resp, err := handleS3UploadError(&s3UploadStatusError{StatusCode: c.status, Body: c.body})
			if err != nil || resp == nil {
				t.Fatalf("%d: %v, %v", c.status, resp, err)
			}
			var body struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(resp.Body, &body)
			if resp.StatusCode != c.wantStatus || body.Code != c.wantCode {
				t.Errorf("S3 %d (%s) answered %d %q; want %d %q", c.status, c.name, resp.StatusCode, body.Code, c.wantStatus, c.wantCode)
			}
		})
	}
}
