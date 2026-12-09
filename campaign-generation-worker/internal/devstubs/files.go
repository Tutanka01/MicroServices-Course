package devstubs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// kindRule is what file-service accepts for a file kind (openapi storeFile).
type kindRule struct {
	campaign     bool // campaignId required (else forbidden)
	task         bool // taskId and run required (else forbidden); idempotent upload
	maxBytes     int64
	contentTypes []string
}

var kindRules = map[string]kindRule{
	"brief": {campaign: true, maxBytes: 20 << 20, contentTypes: []string{
		"application/pdf", "text/plain", "text/markdown",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation",
	}},
	"asset":   {campaign: true, task: true, maxBytes: 100 << 20, contentTypes: []string{"text/markdown", "image/png", "image/jpeg", "image/webp", "video/mp4"}},
	"package": {campaign: true, task: true, maxBytes: 200 << 20, contentTypes: []string{"application/zip"}},
	"logo":    {maxBytes: 2 << 20, contentTypes: []string{"image/png", "image/jpeg"}},
}

var (
	fileIDPattern = regexp.MustCompile(`^file_[a-z2-7]{26}$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// uploadKey is the idempotency key of asset and package uploads (file-service D6).
type uploadKey struct {
	companyID, taskID, kind string
	run                     int
}

// storedFile is a file kept by the stub.
type storedFile struct {
	FileInfo
	content []byte
}

// FileInfo is the metadata of a stored file (FileMetadata of file-service).
type FileInfo struct {
	FileID      string    `json:"fileId"`
	CompanyID   string    `json:"companyId"`
	Kind        string    `json:"kind"`
	ContentType string    `json:"contentType"`
	SizeBytes   int64     `json:"sizeBytes"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"createdAt"`
	CampaignID  string    `json:"campaignId,omitempty"`
	TaskID      string    `json:"taskId,omitempty"`
	Run         int       `json:"run,omitempty"`
	Filename    string    `json:"filename,omitempty"`
}

// storedAnswer is the StoredFile answer of an upload.
type storedAnswer struct {
	FileID      string    `json:"fileId"`
	CompanyID   string    `json:"companyId"`
	Kind        string    `json:"kind"`
	ContentType string    `json:"contentType"`
	SizeBytes   int64     `json:"sizeBytes"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (f FileInfo) answer() storedAnswer {
	return storedAnswer{f.FileID, f.CompanyID, f.Kind, f.ContentType, f.SizeBytes, f.SHA256, f.CreatedAt}
}

// Files returns the metadata of every stored file, oldest first (tests, GET /dev/files).
func (s *Server) Files() []FileInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]FileInfo, 0, len(s.files))
	for _, f := range s.files {
		out = append(out, f.FileInfo)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Content returns the bytes of a stored file (tests).
func (s *Server) Content(fileID string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[fileID]
	if !ok {
		return nil, false
	}
	return slices.Clone(f.content), true
}

func (s *Server) listFiles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"files": s.Files()})
}

// storeFile is POST /internal/v1/files: raw body, metadata in the query.
// Checks in the order of file-service: parameters and labels → Content-Type
// → Content-Length → idempotency → body size and SHA-256.
func (s *Server) storeFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	info := FileInfo{
		CompanyID:  q.Get("companyId"),
		Kind:       q.Get("kind"),
		CampaignID: q.Get("campaignId"),
		TaskID:     q.Get("taskId"),
		Filename:   q.Get("filename"),
	}
	rule, ok := kindRules[info.Kind]
	if !ok {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "kind must be one of brief, asset, package, logo.")
		return
	}
	if q.Has("run") {
		n, err := strconv.Atoi(q.Get("run"))
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "run must be an integer >= 1.")
			return
		}
		info.Run = n
	}
	if msg := checkLabels(info, rule); msg != "" {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", msg)
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Content-Type is missing or invalid.")
		return
	}
	if !slices.Contains(rule.contentTypes, mediaType) {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_FILE_TYPE", "This content type is not allowed for this kind of file.")
		return
	}
	info.ContentType = mediaType
	sum := r.Header.Get("X-Content-SHA256")
	if sum != "" && !sha256Pattern.MatchString(sum) {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "X-Content-SHA256 must be 64 hex characters.")
		return
	}
	switch {
	case r.ContentLength < 0:
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "Content-Length is required.")
		return
	case r.ContentLength == 0:
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "The file is empty.")
		return
	case r.ContentLength > rule.maxBytes:
		writeError(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "The file exceeds the size limit of its kind.")
		return
	}

	key := uploadKey{companyID: info.CompanyID, taskID: info.TaskID, kind: info.Kind, run: info.Run}
	if rule.task {
		s.mu.Lock()
		id, replay := s.keys[key]
		var first FileInfo
		if replay {
			first = s.files[id].FileInfo
		}
		s.mu.Unlock()
		if replay {
			// Idempotent replay: the body is not read, the first file is answered.
			writeJSON(w, http.StatusOK, first.answer())
			return
		}
	}

	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rule.maxBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "The file exceeds the size limit of its kind.")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "The body could not be read.")
		return
	}
	digest := sha256.Sum256(content)
	info.SHA256 = hex.EncodeToString(digest[:])
	if sum != "" && !strings.EqualFold(sum, info.SHA256) {
		writeError(w, http.StatusBadRequest, "CHECKSUM_MISMATCH", "The received content does not match X-Content-SHA256.")
		return
	}
	info.SizeBytes = int64(len(content))
	info.FileID = newFileID()
	info.CreatedAt = s.now().UTC().Truncate(time.Second)

	s.mu.Lock()
	if id, replay := s.keys[key]; rule.task && replay {
		// Another upload of the same key won the race: answer its file.
		first := s.files[id].FileInfo
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, first.answer())
		return
	}
	s.files[info.FileID] = &storedFile{FileInfo: info, content: content}
	if rule.task {
		s.keys[key] = info.FileID
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, info.answer())
}

// checkLabels returns the validation message of the labels of info, "" when valid.
func checkLabels(info FileInfo, rule kindRule) string {
	if !domain.ValidID(info.CompanyID) {
		return "companyId is missing or invalid."
	}
	hasTask := info.TaskID != "" || info.Run != 0
	switch {
	case rule.campaign && !domain.ValidID(info.CampaignID):
		return "campaignId is required for kind " + info.Kind + "."
	case !rule.campaign && info.CampaignID != "":
		return "campaignId is forbidden for kind " + info.Kind + "."
	case rule.task && (!domain.ValidID(info.TaskID) || info.Run < 1):
		return "taskId and run (>= 1) are required for kind " + info.Kind + "."
	case !rule.task && hasTask:
		return "taskId and run are forbidden for kind " + info.Kind + "."
	}
	return ""
}

// lookup returns the file fileID of companyID, answering the error itself
// when there is none: a file of another company is "not found" (never 403).
func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (*storedFile, bool) {
	fileID, companyID := r.PathValue("fileId"), r.URL.Query().Get("companyId")
	if !fileIDPattern.MatchString(fileID) || !domain.ValidID(companyID) {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "fileId or companyId is missing or invalid.")
		return nil, false
	}
	s.mu.Lock()
	f, ok := s.files[fileID]
	s.mu.Unlock()
	if !ok || f.CompanyID != companyID {
		writeError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "File not found.")
		return nil, false
	}
	return f, true
}

// getFileReference is GET /internal/v1/files/{fileId}?companyId=….
func (s *Server) getFileReference(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.lookup(w, r); ok {
		writeJSON(w, http.StatusOK, f.FileInfo)
	}
}

// getFileContent is GET /internal/v1/files/{fileId}/content?companyId=…,
// with the ownership headers.
func (s *Server) getFileContent(w http.ResponseWriter, r *http.Request) {
	f, ok := s.lookup(w, r)
	if !ok {
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.ContentType)
	h.Set("X-Company-Id", f.CompanyID)
	if f.CampaignID != "" {
		h.Set("X-Campaign-Id", f.CampaignID)
	}
	if f.TaskID != "" {
		h.Set("X-Task-Id", f.TaskID)
	}
	h.Set("X-Content-SHA256", f.SHA256)
	h.Set("ETag", `"`+f.SHA256+`"`)
	http.ServeContent(w, r, "", f.CreatedAt, bytes.NewReader(f.content))
}
