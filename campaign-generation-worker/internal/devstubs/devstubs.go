// Package devstubs stands in for the internal services the worker calls, on
// the dev stack (cmd/devstubs) and in tests: best-practices (guidelines),
// auth-company (brand profiles) and file-service (store and read files).
//
// Guidelines and profiles come from the embedded fixtures (fixtures/*.json):
// each entry maps a request to its answer, so a fixture can also answer
// wrongly on purpose (another version, another company). Files are kept in
// memory and lost at restart.
//
// The stub follows the contracts the worker relies on (docs/design.md §3.2,
// file-service/docs/openapi.yaml): routes, status codes, error envelope,
// idempotent uploads on (companyId, taskId, run, kind), ownership headers,
// 404 for a file of another company and for any internal request carrying
// X-Forwarded-*. It does not check magic bytes, has no authentication and no
// public route.
package devstubs

import (
	"crypto/rand"
	"embed"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

//go:embed fixtures/*.json
var fixtureFiles embed.FS

// Server is the stub of the three services. It is an http.Handler.
type Server struct {
	mux        *http.ServeMux
	logger     *slog.Logger
	now        func() time.Time
	guidelines map[[2]string]json.RawMessage // (channel, version) → answer
	profiles   map[[2]string]json.RawMessage // (companyId, version) → answer

	mu    sync.Mutex
	files map[string]*storedFile // by fileId
	keys  map[uploadKey]string   // idempotency key → fileId
}

// New returns a stub serving the embedded fixtures. A nil logger discards.
func New(logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s := &Server{
		mux:    http.NewServeMux(),
		logger: logger,
		now:    time.Now,
		files:  map[string]*storedFile{},
		keys:   map[uploadKey]string{},
	}
	var err error
	if s.guidelines, err = loadFixture("fixtures/guidelines.json", func(e fixtureEntry) [2]string {
		return [2]string{e.Channel, e.Version}
	}); err != nil {
		return nil, err
	}
	if s.profiles, err = loadFixture("fixtures/profiles.json", func(e fixtureEntry) [2]string {
		return [2]string{e.CompanyID, e.Version}
	}); err != nil {
		return nil, err
	}

	s.mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.mux.HandleFunc("GET /internal/v1/guidelines/{channel}", s.getGuideline)
	s.mux.HandleFunc("GET /internal/v1/companies/{companyId}/profile", s.getProfile)
	s.mux.HandleFunc("POST /internal/v1/files", s.storeFile)
	s.mux.HandleFunc("GET /internal/v1/files/{fileId}", s.getFileReference)
	s.mux.HandleFunc("GET /internal/v1/files/{fileId}/content", s.getFileContent)
	s.mux.HandleFunc("GET /dev/files", s.listFiles)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "Resource not found.")
	})
	return s, nil
}

// fixtureEntry is one request → answer pair of a fixture file.
type fixtureEntry struct {
	Channel   string          `json:"channel"`
	CompanyID string          `json:"companyId"`
	Version   string          `json:"version"`
	Answer    json.RawMessage `json:"answer"`
}

func loadFixture(name string, key func(fixtureEntry) [2]string) (map[[2]string]json.RawMessage, error) {
	raw, err := fixtureFiles.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var f struct {
		Entries []fixtureEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	out := make(map[[2]string]json.RawMessage, len(f.Entries))
	for _, e := range f.Entries {
		k := key(e)
		if _, dup := out[k]; dup || len(e.Answer) == 0 {
			return nil, fmt.Errorf("%s: duplicate or empty entry %v", name, k)
		}
		out[k] = e.Answer
	}
	return out, nil
}

// ServeHTTP implements http.Handler: correlation ID, X-Forwarded-* refusal on
// internal routes, and one log line per request (method, route, status: no
// query string, no body).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-Correlation-ID")
	if !domain.ValidCorrelationID(id) {
		id = randomHex(16)
	}
	w.Header().Set("X-Correlation-ID", id)
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	start := s.now()

	if strings.HasPrefix(r.URL.Path, "/internal/") &&
		(r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Host") != "") {
		writeError(rec, http.StatusNotFound, "RESOURCE_NOT_FOUND", "Resource not found.")
	} else {
		s.mux.ServeHTTP(rec, r)
	}

	_, pattern := s.mux.Handler(r)
	s.logger.Info("request", slog.String("method", r.Method), slog.String("route", pattern),
		slog.Int("status", rec.status), slog.String("correlationId", id),
		slog.Int64("durationMs", s.now().Sub(start).Milliseconds()))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) getGuideline(w http.ResponseWriter, r *http.Request) {
	answer, ok := s.guidelines[[2]string{r.PathValue("channel"), r.URL.Query().Get("version")}]
	if !ok {
		writeError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "Guideline not found.")
		return
	}
	writeRaw(w, http.StatusOK, answer)
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	answer, ok := s.profiles[[2]string{r.PathValue("companyId"), r.URL.Query().Get("version")}]
	if !ok {
		writeError(w, http.StatusNotFound, "RESOURCE_NOT_FOUND", "Company profile not found.")
		return
	}
	writeRaw(w, http.StatusOK, answer)
}

// writeJSON writes v as the JSON answer.
func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "cannot encode answer", http.StatusInternalServerError)
		return
	}
	writeRaw(w, status, body)
}

func writeRaw(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError writes the error envelope of the services:
// {"error": {"code", "message"}, "correlationId"}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	type errorBody struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	writeJSON(w, status, struct {
		Error         errorBody `json:"error"`
		CorrelationID string    `json:"correlationId"`
	}{errorBody{code, message}, w.Header().Get("X-Correlation-ID")})
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newFileID returns "file_" + 26 lowercase base32 characters (128 random
// bits), the format of file-service.
func newFileID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "file_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}
