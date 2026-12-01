package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	stdhttp "net/http"
	"reflect"
	"strconv"
	"strings"

	sunov0 "github.com/aapeli/suno2api-go/api/suno/v0"
	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/encoding/protojson"
	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	stdprotojson "google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	maxControlPlaneBodyBytes = 1 << 20  // 1 MiB for /api/ JSON requests
	maxV0RequestBodyBytes    = 32 << 20 // 32 MiB for /v0/ audio uploads
)

var (
	v0MarshalOpts = stdprotojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: true,
	}
	v0UnmarshalOpts = stdprotojson.UnmarshalOptions{
		DiscardUnknown: true,
	}
)

func isV0Path(path string) bool {
	return path == "/v0" || strings.HasPrefix(path, "/v0/")
}

func isSunoCompatPath(path string) bool {
	return path == "/suno" || strings.HasPrefix(path, "/suno/")
}

func isDataPlanePath(path string) bool {
	return isV0Path(path) || isSunoCompatPath(path)
}

// The control-plane (/api/) HTTP API speaks protojson: lowerCamelCase field
// names (matching the generated OpenAPI document), every field present even at
// its zero value, RFC 3339 timestamps, and unknown request fields ignored.
// The data-plane (/v0/) HTTP API speaks native snake_case protojson with
// unpopulated fields emitted (so wrapper types serialize as null and empty
// lists as [], while unset proto3 optional fields remain omitted), matching
// Suno's official /v0/ contract.

// requestDecoder wraps decodeRequest with a pre-decode /v0/ Bearer guard so
// unauthenticated or invalid /v0/ callers are rejected before buffering up to
// 32 MiB of multipart or JSON body.
func requestDecoder(v0Auth func(ctx context.Context, authHeader string) (bool, error)) http.DecodeRequestFunc {
	return func(r *stdhttp.Request, v any) error {
		if isDataPlanePath(r.URL.Path) && v0Auth != nil {
			ok, err := v0Auth(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				return err
			}
			if !ok {
				return kerrors.Unauthorized("UNAUTHORIZED", "Missing or invalid API key")
			}
		}
		return decodeRequest(r, v)
	}
}

func decodeRequest(r *stdhttp.Request, v any) error {
	msg, ok := protoTarget(v)
	if !ok {
		return http.DefaultRequestDecoder(r, v)
	}
	if isDataPlanePath(r.URL.Path) {
		return decodeV0Request(r, msg)
	}
	limited := io.LimitReader(r.Body, maxControlPlaneBodyBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return kerrors.BadRequest("BAD_REQUEST", "Failed to read request body")
	}
	if len(data) > maxControlPlaneBodyBytes {
		return kerrors.New(stdhttp.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds maximum allowed size")
	}
	if len(data) == 0 {
		return nil
	}
	if err := protojson.UnmarshalOptions.Unmarshal(data, msg); err != nil {
		return kerrors.BadRequest("VALIDATION_ERROR", "request body is not valid JSON for this endpoint")
	}
	return nil
}

func decodeV0Request(r *stdhttp.Request, msg proto.Message) error {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/") {
		switch req := msg.(type) {
		case *sunov0.V0UploadAudioRequest:
			return decodeV0MultipartUpload(r, req)
		case *sunov0.V0UploadVoiceRecordingRequest:
			return decodeV0MultipartVoiceRecording(r, req)
		}
	}
	limited := io.LimitReader(r.Body, maxV0RequestBodyBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return kerrors.BadRequest("BAD_REQUEST", "Failed to read request body")
	}
	if len(data) > maxV0RequestBodyBytes {
		return kerrors.New(stdhttp.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds maximum allowed size")
	}
	if len(data) == 0 {
		return nil
	}
	if err := v0UnmarshalOpts.Unmarshal(data, msg); err != nil {
		return kerrors.BadRequest("INVALID_REQUEST", "invalid JSON body")
	}
	return nil
}

// v0MultipartUpload is a decoded /v0/ multipart upload: its "file" part and
// the form it came in.
type v0MultipartUpload struct {
	file []byte
	// name is the file part's file name, which may be empty.
	name string
	form *multipart.Form
}

// removeTemp deletes the temporary files ParseMultipartForm may have
// written for large uploads.
func (u *v0MultipartUpload) removeTemp() {
	if u != nil && u.form != nil {
		_ = u.form.RemoveAll()
	}
}

// readV0MultipartUpload reads the "file" part of a multipart /v0/ upload.
func readV0MultipartUpload(r *stdhttp.Request) (*v0MultipartUpload, error) {
	r.Body = stdhttp.MaxBytesReader(nil, r.Body, maxV0RequestBodyBytes)
	if err := r.ParseMultipartForm(maxV0RequestBodyBytes); err != nil {
		var maxErr *stdhttp.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, kerrors.New(stdhttp.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds maximum allowed size")
		}
		return nil, kerrors.BadRequest("INVALID_REQUEST", "invalid multipart/form-data body")
	}
	upload := &v0MultipartUpload{form: r.MultipartForm}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		upload.removeTemp()
		return nil, kerrors.BadRequest("INVALID_REQUEST", `multipart field "file" is required`)
	}
	defer func() { _ = f.Close() }()
	upload.file, err = io.ReadAll(io.LimitReader(f, maxV0RequestBodyBytes+1))
	if err != nil {
		upload.removeTemp()
		return nil, kerrors.BadRequest("BAD_REQUEST", "Failed to read uploaded file")
	}
	if len(upload.file) > maxV0RequestBodyBytes {
		upload.removeTemp()
		return nil, kerrors.New(stdhttp.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds maximum allowed size")
	}
	if hdr != nil {
		upload.name = hdr.Filename
	}
	return upload, nil
}

func decodeV0MultipartUpload(r *stdhttp.Request, dst *sunov0.V0UploadAudioRequest) error {
	upload, err := readV0MultipartUpload(r)
	if err != nil {
		return err
	}
	defer upload.removeTemp()
	dst.File = upload.file
	dst.Title = r.FormValue("title")
	dst.Filename = upload.name
	return nil
}

// decodeV0MultipartVoiceRecording reads POST /v0/voices/recordings, whose
// options are plain form fields next to the file.
func decodeV0MultipartVoiceRecording(r *stdhttp.Request, dst *sunov0.V0UploadVoiceRecordingRequest) error {
	upload, err := readV0MultipartUpload(r)
	if err != nil {
		return err
	}
	defer upload.removeTemp()
	dst.File = upload.file
	dst.Filename = upload.name
	dst.RecordingType = r.FormValue("recording_type")
	dst.VoiceRecordingId = r.FormValue("voice_recording_id")
	// The vocal range is optional, so a field left out stays unset.
	for _, field := range []struct {
		name  string
		value **float64
	}{
		{"vocal_start_s", &dst.VocalStartS},
		{"vocal_end_s", &dst.VocalEndS},
	} {
		raw := strings.TrimSpace(r.FormValue(field.name))
		if raw == "" {
			continue
		}
		value, perr := strconv.ParseFloat(raw, 64)
		if perr != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return kerrors.BadRequest("INVALID_REQUEST", field.name+" must be a finite number")
		}
		*field.value = &value
	}
	return nil
}

// protoTarget finds the message to decode into. Handlers bind either the
// request (*Req) or, for `body: "field"` routes, the address of a message
// field (**Field), which is allocated here when nil.
func protoTarget(v any) (proto.Message, bool) {
	if msg, ok := v.(proto.Message); ok {
		return msg, true
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return nil, false
	}
	elem := rv.Elem()
	if elem.Kind() != reflect.Pointer || !elem.Type().Implements(protoMessageType) {
		return nil, false
	}
	if elem.IsNil() {
		elem.Set(reflect.New(elem.Type().Elem()))
	}
	return elem.Interface().(proto.Message), true
}

var protoMessageType = reflect.TypeFor[proto.Message]()

func encodeResponse(w stdhttp.ResponseWriter, r *stdhttp.Request, v any) error {
	msg, ok := v.(proto.Message)
	if !ok {
		return http.DefaultResponseEncoder(w, r, v)
	}
	var (
		data []byte
		err  error
	)
	if isDataPlanePath(r.URL.Path) {
		data, err = v0MarshalOpts.Marshal(msg)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, err = w.Write(data)
		return err
	}
	data, err = protojson.MarshalOptions.Marshal(msg)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, err = w.Write(data)
	return err
}

// errorBody is the one error shape the API returns:
// {"code": "...", "message": "...", "details": {...}}. code is stable
// snake_case the frontend translates; message is an English fallback.
type errorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details map[string]string `json:"details,omitempty"`
}

// Fallback codes for errors that carry no reason of their own.
var statusCodes = map[int]string{
	400: "bad_request",
	401: "unauthorized",
	403: "forbidden",
	404: "not_found",
	405: "method_not_allowed",
	409: "conflict",
	413: "payload_too_large",
	422: "validation_error",
	429: "rate_limited",
	499: "client_closed_request",
	503: "service_unavailable",
	504: "timeout",
}

// Reasons Kratos itself raises, renamed to the API's codes.
var kratosReasons = map[string]string{
	"CODEC":     "bad_request",
	"VALIDATOR": "validation_error",
}

type v0ErrorBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type sunoCompatErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

func encodeError(w stdhttp.ResponseWriter, r *stdhttp.Request, err error) {
	se := kerrors.FromError(err)
	status := int(se.Code)
	if isV0Path(r.URL.Path) {
		encodeV0Error(w, r, se, status, err)
		return
	}
	if isSunoCompatPath(r.URL.Path) {
		encodeSunoCompatError(w, r, se, status, err)
		return
	}
	body := errorBody{Code: errorCode(se), Message: se.Message, Details: se.Metadata}
	if status >= 500 && status != 503 && status != 504 {
		// Never leak internals: log the cause, return a generic body.
		log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		body = errorBody{Code: "internal_error", Message: "Internal server error"}
		status = stdhttp.StatusInternalServerError
	}
	writeError(w, status, body)
}

func encodeSunoCompatError(w stdhttp.ResponseWriter, r *stdhttp.Request, se *kerrors.Error, status int, rawErr error) {
	code := errorCode(se)
	if se.Reason == "VALIDATOR" || se.Reason == "CODEC" {
		code = "invalid_request"
	}
	msg := se.Message
	if status >= 500 && status != 502 && status != 503 && status != 504 {
		log.Error("suno compat request failed", "method", r.Method, "path", r.URL.Path, "err", rawErr)
		code = "internal_error"
		msg = "Internal server error"
		status = stdhttp.StatusInternalServerError
	}
	data, err := json.Marshal(sunoCompatErrorBody{Code: code, Message: msg, Data: nil})
	if err != nil {
		w.WriteHeader(stdhttp.StatusInternalServerError)
		return
	}
	if w.Header().Get("X-Request-Id") == "" {
		w.Header().Set("X-Request-Id", uuid.NewString())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func encodeV0Error(w stdhttp.ResponseWriter, r *stdhttp.Request, se *kerrors.Error, status int, rawErr error) {
	code := errorCode(se)
	if se.Reason == "VALIDATOR" || se.Reason == "CODEC" {
		code = "invalid_request"
	}
	msg := se.Message
	if status >= 500 && status != 502 && status != 503 && status != 504 {
		log.Error("v0 request failed", "method", r.Method, "path", r.URL.Path, "err", rawErr)
		code = "internal_error"
		msg = "Internal server error"
		status = stdhttp.StatusInternalServerError
	}
	data, err := json.Marshal(v0ErrorBody{Error: msg, Code: code})
	if err != nil {
		w.WriteHeader(stdhttp.StatusInternalServerError)
		return
	}
	if w.Header().Get("X-Request-Id") == "" {
		w.Header().Set("X-Request-Id", uuid.NewString())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// errorCode turns an error reason enum name (TODO_NOT_FOUND) into the wire
// code (todo_not_found).
func errorCode(se *kerrors.Error) string {
	if code, ok := kratosReasons[se.Reason]; ok {
		return code
	}
	if se.Reason != "" {
		return strings.ToLower(se.Reason)
	}
	if code, ok := statusCodes[int(se.Code)]; ok {
		return code
	}
	return "internal_error"
}

func writeError(w stdhttp.ResponseWriter, status int, body errorBody) {
	data, err := json.Marshal(body)
	if err != nil {
		w.WriteHeader(stdhttp.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// apiStatus answers unmatched /api/ requests in the API's error shape.
func apiStatus(status int, message string) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, _ *stdhttp.Request) {
		writeError(w, status, errorBody{Code: statusCodes[status], Message: message})
	})
}

var errMissingCSRFHeader = errors.New("missing X-Requested-With header")

// csrfGuard rejects unsafe /api/ requests without X-Requested-With. Browsers
// cannot add a custom header to a cross-site request without a CORS
// preflight, and the API grants no CORS, so together with SameSite=Lax
// session cookies this stops cross-site form posts and fetches. Non-browser
// clients simply send the header.
func csrfGuard(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && !safeMethod(r.Method) &&
			r.Header.Get("X-Requested-With") == "" && !hasBearerAuth(r) {
			writeError(w, stdhttp.StatusForbidden, errorBody{Code: "csrf_failed", Message: errMissingCSRFHeader.Error()})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hasBearerAuth(r *stdhttp.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) <= 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return false
	}
	tok := strings.TrimSpace(auth[7:])
	return strings.HasPrefix(tok, biz.AdminAPIKeyPrefix)
}

func safeMethod(method string) bool {
	switch method {
	case stdhttp.MethodGet, stdhttp.MethodHead, stdhttp.MethodOptions:
		return true
	}
	return false
}
