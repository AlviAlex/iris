package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Server exposes the HTTP API and optional static React frontend for IRIS.
type Server struct {
	gw             *gateway.Gateway
	maxUploadBytes int64
	webDistDir     string
	mux            *http.ServeMux
}

// NewServer builds an HTTP handler wired to the IRIS Gateway.
func NewServer(gw *gateway.Gateway, maxUploadBytes int64, webDistDir ...string) *Server {
	if maxUploadBytes <= 0 {
		maxUploadBytes = 2 << 30 // 2 GiB fallback
	}
	dist := ""
	if len(webDistDir) > 0 {
		dist = webDistDir[0]
	}
	s := &Server{
		gw:             gw,
		maxUploadBytes: maxUploadBytes,
		webDistDir:     dist,
		mux:            http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler for serving or httptest.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/api/v1/formats", s.handleFormats)
	s.mux.HandleFunc("/api/v1/metrics/benchmark", s.handleBenchmarkMetrics)
	s.mux.HandleFunc("/api/v1/system/resources", s.handleResources)
	s.mux.HandleFunc("/api/v1/system/journal", s.handleSystemJournal)
	s.mux.HandleFunc("/api/v1/system/gc", s.handleSystemGC)
	s.mux.HandleFunc("/api/v1/dictionaries/train", s.handleDictionaryTrain)
	s.mux.HandleFunc("/api/v1/jobs", s.handleJobsCollection)
	s.mux.HandleFunc("/api/v1/jobs/", s.handleJobItem)
	s.mux.HandleFunc("/api/v1/objects", s.handleObjectsCollection)
	s.mux.HandleFunc("/api/v1/objects/", s.handleObjectItem)
	s.mux.HandleFunc("/", s.handleStaticWeb)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := s.gw.HealthCheck(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "unhealthy",
			"error":  err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleFormats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	formats := s.gw.SupportedFormats()
	writeJSON(w, http.StatusOK, map[string]any{
		"formats": formats,
		"count":   len(formats),
	})
}

func (s *Server) handleResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	snap := s.gw.ResourceSnapshot(r.Context())
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSystemJournal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	entries, err := s.gw.ListJournal(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gcStats, err := s.gw.GCStats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"gc":      gcStats,
	})
}

func (s *Server) handleSystemGC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	retireIdentity := r.URL.Query().Get("retire_identity") == "true"
	retired, deleted, err := s.gw.RunMaintenanceSweep(r.Context(), 0, !retireIdentity)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gcStats, _ := s.gw.GCStats(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"retired_count": retired,
		"deleted_keys":  deleted,
		"deleted_count": len(deleted),
		"gc":            gcStats,
	})
}

func (s *Server) handleDictionaryTrain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	format := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	minSamples := 3
	if raw := r.URL.Query().Get("min_samples"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			minSamples = n
		}
	}
	rec, err := s.gw.TrainDictionaryForFormat(r.Context(), format, minSamples, 256<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleBenchmarkMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	metrics, err := s.gw.BenchmarkMetrics(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, metrics)
}

func (s *Server) handleJobsCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	jobs, err := s.gw.ListJobs(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if jobs == nil {
		jobs = []manifest.OptimizationJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs":  jobs,
		"count": len(jobs),
	})
}

func (s *Server) handleJobItem(w http.ResponseWriter, r *http.Request) {
	tail := strings.TrimPrefix(r.URL.Path, "/api/v1/jobs/")
	if tail == "" {
		writeError(w, http.StatusBadRequest, "missing job id")
		return
	}
	if strings.HasSuffix(tail, "/cancel") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimSuffix(tail, "/cancel"), "/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, http.StatusBadRequest, "invalid job id")
			return
		}
		if err := s.gw.CancelJob(r.Context(), id); err != nil {
			if errors.Is(err, catalog.ErrJobNotFound) {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		job, _ := s.gw.GetJob(r.Context(), id)
		writeJSON(w, http.StatusOK, job)
		return
	}

	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if strings.Contains(tail, "/") {
		writeError(w, http.StatusNotFound, "unknown endpoint")
		return
	}
	job, err := s.gw.GetJob(r.Context(), tail)
	if err != nil {
		if errors.Is(err, catalog.ErrJobNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleObjectsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.handleUpload(w, r, false)
	case http.MethodPut:
		s.handleUpload(w, r, true)
	case http.MethodGet:
		s.handleList(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleObjectItem(w http.ResponseWriter, r *http.Request) {
	tail := strings.TrimPrefix(r.URL.Path, "/api/v1/objects/")
	if tail == "" {
		writeError(w, http.StatusBadRequest, "missing object id")
		return
	}

	if strings.HasSuffix(tail, "/metadata") {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimSuffix(tail, "/metadata"), "/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, http.StatusBadRequest, "invalid object id")
			return
		}
		s.handleMetadata(w, r, id)
		return
	}

	if strings.HasSuffix(tail, "/optimize") {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimSuffix(tail, "/optimize"), "/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, http.StatusBadRequest, "invalid object id")
			return
		}
		s.handleOptimize(w, r, id)
		return
	}

	if strings.Contains(tail, "/") {
		writeError(w, http.StatusNotFound, "unknown endpoint")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleDownload(w, r, tail)
	case http.MethodHead:
		s.handleHead(w, r, tail)
	case http.MethodDelete:
		s.handleDelete(w, r, tail)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request, replaceExisting bool) {
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUploadBytes)

	contentTypeHeader := r.Header.Get("Content-Type")
	mediaType, params, _ := mime.ParseMediaType(contentTypeHeader)

	var in gateway.UploadInput
	in.LogicalKey = r.URL.Query().Get("logical_key")
	in.Filename = r.URL.Query().Get("filename")
	in.OptimizeLevel = r.URL.Query().Get("level")
	in.OptimizeMode = r.URL.Query().Get("mode")
	in.ReplaceExisting = replaceExisting

	if strings.HasPrefix(mediaType, "multipart/form-data") {
		boundary := params["boundary"]
		if boundary == "" {
			writeError(w, http.StatusBadRequest, "missing multipart boundary")
			return
		}
		mr := multipart.NewReader(r.Body, boundary)

		var filePart *multipart.Part
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				if isMaxBytesErr(err) {
					writeError(w, http.StatusRequestEntityTooLarge, "upload exceeds maximum allowed size")
					return
				}
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid multipart stream: %v", err))
				return
			}
			formName := part.FormName()
			if formName == "logical_key" && in.LogicalKey == "" {
				b, _ := io.ReadAll(io.LimitReader(part, 4096))
				in.LogicalKey = strings.TrimSpace(string(b))
				_ = part.Close()
				continue
			}
			if formName == "level" && in.OptimizeLevel == "" {
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				in.OptimizeLevel = strings.TrimSpace(string(b))
				_ = part.Close()
				continue
			}
			if formName == "mode" && in.OptimizeMode == "" {
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				in.OptimizeMode = strings.TrimSpace(string(b))
				_ = part.Close()
				continue
			}
			if formName == "file" {
				filePart = part
				break
			}
			_ = part.Close()
		}

		if filePart == nil {
			writeError(w, http.StatusBadRequest, "multipart request must include a 'file' field")
			return
		}
		defer filePart.Close()

		if in.Filename == "" {
			in.Filename = filePart.FileName()
		}
		in.ContentType = filePart.Header.Get("Content-Type")
		in.ExpectedSize = nil
		in.Body = filePart
	} else {
		if in.Filename == "" {
			in.Filename = r.Header.Get("X-IRIS-Filename")
		}
		in.ContentType = contentTypeHeader
		if r.ContentLength >= 0 {
			cl := r.ContentLength
			in.ExpectedSize = &cl
		}
		in.Body = r.Body
	}

	summary, err := s.gw.Upload(r.Context(), in)
	if err != nil {
		if isMaxBytesErr(err) {
			writeError(w, http.StatusRequestEntityTooLarge, "upload exceeds maximum allowed size")
			return
		}
		if errors.Is(err, catalog.ErrDuplicateKey) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, summary)
}

func (s *Server) handleOptimize(w http.ResponseWriter, r *http.Request, id string) {
	level := r.URL.Query().Get("level")
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))

	if mode == "async" {
		job, err := s.gw.EnqueueOptimization(r.Context(), id, level)
		if err != nil {
			if errors.Is(err, catalog.ErrNotFound) {
				writeError(w, http.StatusNotFound, err.Error())
				return
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, job)
		return
	}

	res, err := s.gw.OptimizeText(r.Context(), id, level)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	format := r.URL.Query().Get("format")
	items, err := s.gw.ListObjectsFiltered(r.Context(), prefix, format)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []manifest.ObjectSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"objects": items,
		"count":   len(items),
	})
}

func (s *Server) handleMetadata(w http.ResponseWriter, r *http.Request, id string) {
	detail, err := s.gw.GetMetadata(r.Context(), id)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleHead(w http.ResponseWriter, r *http.Request, id string) {
	summary, err := s.gw.HeadObject(r.Context(), id)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	setObjectHeaders(w, summary)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request, id string) {
	removed, err := s.gw.DeleteObject(r.Context(), id)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted_id":   id,
		"removed_keys": removed,
	})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request, id string) {
	if rangeHdr := strings.TrimSpace(r.Header.Get("Range")); rangeHdr != "" {
		s.handleRangeDownload(w, r, id, rangeHdr)
		return
	}

	summary, rc, err := s.gw.OpenDownload(r.Context(), id)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) || errors.Is(err, storage.ErrObjectNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rc.Close()

	setObjectHeaders(w, summary)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		log.Printf("[IRIS download] object=%s stream verification error: %v", id, err)
	}
}

func (s *Server) handleRangeDownload(w http.ResponseWriter, r *http.Request, id, rangeHdr string) {
	summary, err := s.gw.HeadObject(r.Context(), id)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	rep := summary.ActiveRepresentation
	if rep.Engine != "identity" || rep.Codec != "none" {
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", rep.OriginalSize))
		w.Header().Set("X-IRIS-Range-Unsupported", "true")
		writeError(w, http.StatusRequestedRangeNotSatisfiable, gateway.ErrRangeUnsupportedOnTransformed.Error())
		return
	}

	start, end, err := parseByteRange(rangeHdr, rep.OriginalSize)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", rep.OriginalSize))
		writeError(w, http.StatusRequestedRangeNotSatisfiable, err.Error())
		return
	}

	length := end - start + 1
	_, slice, err := s.gw.ReadIdentityRange(r.Context(), id, start, length)
	if err != nil {
		if errors.Is(err, gateway.ErrRangeUnsupportedOnTransformed) {
			w.Header().Set("Accept-Ranges", "none")
			w.Header().Set("X-IRIS-Range-Unsupported", "true")
			writeError(w, http.StatusRequestedRangeNotSatisfiable, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	setObjectHeaders(w, summary)
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, rep.OriginalSize))
	w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(slice)
}

func setObjectHeaders(w http.ResponseWriter, summary manifest.ObjectSummary) {
	rep := summary.ActiveRepresentation
	obj := summary.LogicalObject

	acceptRanges := "none"
	if rep.Engine == "identity" && rep.Codec == "none" {
		acceptRanges = "bytes"
	}

	w.Header().Set("Content-Type", obj.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(rep.OriginalSize, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", obj.OriginalFilename))
	w.Header().Set("ETag", fmt.Sprintf("%q", rep.OriginalSHA256))
	w.Header().Set("Accept-Ranges", acceptRanges)
	w.Header().Set("X-IRIS-Object-ID", obj.ID)
	w.Header().Set("X-IRIS-Logical-Key", obj.LogicalKey)
	w.Header().Set("X-IRIS-Generation", strconv.FormatInt(obj.Generation, 10))
	w.Header().Set("X-IRIS-Representation-ID", rep.ID)
	w.Header().Set("X-IRIS-Representation-Engine", rep.Engine)
	w.Header().Set("X-IRIS-Representation-Codec", rep.Codec)
	w.Header().Set("X-IRIS-Original-SHA256", rep.OriginalSHA256)
}

func parseByteRange(hdr string, totalSize int64) (int64, int64, error) {
	if totalSize <= 0 {
		return 0, 0, fmt.Errorf("cannot satisfy byte range on 0-byte object")
	}
	if !strings.HasPrefix(hdr, "bytes=") {
		return 0, 0, fmt.Errorf("unsupported range unit")
	}
	spec := strings.TrimPrefix(hdr, "bytes=")
	if strings.Contains(spec, ",") {
		return 0, 0, fmt.Errorf("multi-range requests are not supported")
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("malformed range header")
	}

	var start, end int64
	var err error
	if parts[0] == "" {
		suffixLen, serr := strconv.ParseInt(parts[1], 10, 64)
		if serr != nil || suffixLen <= 0 {
			return 0, 0, fmt.Errorf("invalid suffix range")
		}
		if suffixLen >= totalSize {
			start = 0
		} else {
			start = totalSize - suffixLen
		}
		end = totalSize - 1
		return start, end, nil
	}

	start, err = strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= totalSize {
		return 0, 0, fmt.Errorf("range start out of bounds")
	}
	if parts[1] == "" {
		end = totalSize - 1
	} else {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return 0, 0, fmt.Errorf("invalid range end")
		}
		if end >= totalSize {
			end = totalSize - 1
		}
	}
	return start, end, nil
}

func (s *Server) handleStaticWeb(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "api endpoint not found")
		return
	}
	if s.webDistDir == "" {
		http.NotFound(w, r)
		return
	}
	indexPath := filepath.Join(s.webDistDir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		http.NotFound(w, r)
		return
	}

	cleaned := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if cleaned == "." || cleaned == "" {
		http.ServeFile(w, r, indexPath)
		return
	}
	target := filepath.Join(s.webDistDir, cleaned)
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		http.ServeFile(w, r, target)
		return
	}
	http.ServeFile(w, r, indexPath)
}

func isMaxBytesErr(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
