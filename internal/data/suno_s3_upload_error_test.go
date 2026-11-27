package data

import (
	"encoding/json"
	"net/http"
	"testing"
)

// S3 refusing the file (400, 413) is about what was sent, which every
// account would be refused the same: it is the client's error, not a fault
// to fail over and cool accounts down for. A 403 may be the signature Suno
// handed out, and a 5xx is S3's: those stay the upstream's.
func TestS3UploadRefusalIsTheClients(t *testing.T) {
	for _, c := range []struct {
		status     int
		wantStatus int
		wantCode   string
	}{
		{http.StatusBadRequest, http.StatusBadRequest, "upload_rejected"},
		{http.StatusRequestEntityTooLarge, http.StatusBadRequest, "upload_rejected"},
		{http.StatusForbidden, http.StatusBadGateway, "upload_failed"},
		{http.StatusTooManyRequests, http.StatusBadGateway, "upload_failed"},
		{http.StatusServiceUnavailable, http.StatusBadGateway, "upload_failed"},
	} {
		resp, err := handleS3UploadError(&s3UploadStatusError{StatusCode: c.status, Body: "<Error/>"})
		if err != nil || resp == nil {
			t.Fatalf("%d: %v, %v", c.status, resp, err)
		}
		var body struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(resp.Body, &body)
		if resp.StatusCode != c.wantStatus || body.Code != c.wantCode {
			t.Errorf("S3 %d answered %d %q; want %d %q", c.status, resp.StatusCode, body.Code, c.wantStatus, c.wantCode)
		}
	}
}
