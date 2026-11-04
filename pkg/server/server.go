package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iris/pkg/codec"
	"iris/pkg/pipeline"
	"iris/pkg/retrieval"
	"iris/pkg/storage"
	"net/http"
	"strings"
)

// Server provides HTTP REST APIs and an interactive visual UI for IRIS.
type Server struct {
	pipeline  *pipeline.Pipeline
	retriever *retrieval.RetrievalEngine
	store     storage.ObjectStore
	port      int
}

// NewServer creates a new IRIS HTTP server.
func NewServer(store storage.ObjectStore, port int) *Server {
	if port <= 0 {
		port = 8080
	}
	reg := codec.NewDefaultRegistry()
	return &Server{
		pipeline:  pipeline.NewPipeline(store, 2*1024*1024),
		retriever: retrieval.NewRetrievalEngine(store, reg),
		store:     store,
		port:      port,
	}
}

// Start begins listening on the configured HTTP port.
func (s *Server) Start() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleDashboard)
	mux.HandleFunc("/api/upload", s.handleUpload)
	mux.HandleFunc("/api/retrieve/", s.handleRetrieve)
	mux.HandleFunc("/api/manifests", s.handleManifests)
	mux.HandleFunc("/api/manifests/", s.handleManifestDetail)

	addr := fmt.Sprintf(":%d", s.port)
	fmt.Printf("[IRIS Server] Listening on http://localhost%s\n", addr)
	return http.ListenAndServe(addr, mux)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	file, header, err := r.FormFile("file")
	fileName := "uploaded_payload"
	var reader io.Reader = r.Body

	if err == nil {
		defer file.Close()
		fileName = header.Filename
		reader = file
	} else if r.URL.Query().Get("name") != "" {
		fileName = r.URL.Query().Get("name")
	}

	result, err := s.pipeline.Ingest(r.Context(), fileName, reader)
	if err != nil {
		http.Error(w, fmt.Sprintf("Ingestion pipeline failed: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (s *Server) handleRetrieve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/retrieve/")
	if id == "" {
		http.Error(w, "Missing manifest ID", http.StatusBadRequest)
		return
	}

	manifest, err := s.store.GetManifest(r.Context(), id)
	if err != nil {
		http.Error(w, fmt.Sprintf("Manifest not found: %v", err), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", manifest.OriginalMIME)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", manifest.FileName))

	_, err = s.retriever.Retrieve(r.Context(), id, w)
	if err != nil {
		// If streaming has already started, error handling is limited
		fmt.Printf("[IRIS Retrieval Error] %v\n", err)
	}
}

func (s *Server) handleManifests(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/manifests" {
		s.handleManifestDetail(w, r)
		return
	}

	manifests, err := s.store.ListManifests(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(manifests)
}

func (s *Server) handleManifestDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/manifests/")
	if id == "" {
		http.Error(w, "Missing manifest ID", http.StatusBadRequest)
		return
	}

	manifest, err := s.store.GetManifest(r.Context(), id)
	if err != nil {
		http.Error(w, "Manifest not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(manifest)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	manifests, _ := s.store.ListManifests(context.Background())
	manifestsJSON, _ := json.Marshal(manifests)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	html := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <title>IRIS Pipeline Dashboard</title>
  <style>
    :root {
      --bg: #0f172a;
      --card-bg: #1e293b;
      --border: #334155;
      --primary: #38bdf8;
      --accent: #818cf8;
      --success: #34d399;
      --text: #f8fafc;
      --text-muted: #94a3b8;
    }
    body {
      margin: 0;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      background: var(--bg);
      color: var(--text);
      padding: 24px;
    }
    .header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      border-bottom: 1px solid var(--border);
      padding-bottom: 16px;
      margin-bottom: 24px;
    }
    h1 { margin: 0; font-size: 1.8rem; color: var(--primary); }
    .subtitle { color: var(--text-muted); font-size: 0.95rem; margin-top: 4px; }
    
    .pipeline-grid {
      display: grid;
      grid-template-columns: repeat(6, 1fr);
      gap: 12px;
      margin-bottom: 32px;
    }
    .stage-card {
      background: var(--card-bg);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 16px;
      text-align: center;
      position: relative;
    }
    .stage-num { font-weight: bold; color: var(--accent); font-size: 0.85rem; }
    .stage-title { font-weight: 600; margin: 8px 0; font-size: 1rem; }
    .stage-desc { font-size: 0.8rem; color: var(--text-muted); }

    .upload-box {
      background: var(--card-bg);
      border: 2px dashed var(--border);
      border-radius: 8px;
      padding: 24px;
      text-align: center;
      margin-bottom: 32px;
    }
    input[type="file"] { margin: 12px 0; }
    button {
      background: var(--primary);
      color: #0f172a;
      border: none;
      font-weight: 600;
      padding: 10px 20px;
      border-radius: 6px;
      cursor: pointer;
    }
    button:hover { opacity: 0.9; }

    table {
      width: 100%%;
      border-collapse: collapse;
      background: var(--card-bg);
      border-radius: 8px;
      overflow: hidden;
    }
    th, td {
      padding: 12px 16px;
      text-align: left;
      border-bottom: 1px solid var(--border);
    }
    th { background: #111e38; color: var(--text-muted); font-size: 0.85rem; text-transform: uppercase; }
    .badge {
      display: inline-block;
      padding: 2px 8px;
      border-radius: 4px;
      font-size: 0.75rem;
      font-weight: 600;
      background: #0369a1;
      color: #e0f2fe;
    }
    .badge-openzl { background: #047857; color: #d1fae5; }
    .badge-avif { background: #b45309; color: #fef3c7; }
    .badge-av1 { background: #6d28d9; color: #ede9fe; }
    a.btn-ret { color: var(--primary); text-decoration: none; font-weight: 500; }
    a.btn-ret:hover { text-decoration: underline; }
  </style>
</head>
<body>
  <div class="header">
    <div>
      <h1>IRIS Storage Pipeline</h1>
      <div class="subtitle">Compression-First Bounded Streaming & Media-Boundary Storage Architecture</div>
    </div>
  </div>

  <div class="pipeline-grid">
    <div class="stage-card">
      <div class="stage-num">01</div>
      <div class="stage-title">File Upload</div>
      <div class="stage-desc">Streaming multipart ingestion with bounded buffers</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">02</div>
      <div class="stage-title">File Scanner</div>
      <div class="stage-desc">Magic bytes signature & metadata sniffing</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">03</div>
      <div class="stage-title">Compression Router</div>
      <div class="stage-desc">Dynamic route: OpenZL, AVIF, or AV1</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">04</div>
      <div class="stage-title">Compression Engine</div>
      <div class="stage-desc">Progressive encoding with bounded ring backpressure</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">05</div>
      <div class="stage-title">Storage Chunker</div>
      <div class="stage-desc">AV1 GOP/keyframe media boundary segmentation</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">06</div>
      <div class="stage-title">Cloud Storage</div>
      <div class="stage-desc">Content-addressed objects (CAS) & manifests</div>
    </div>
  </div>

  <div class="upload-box">
    <h3>Ingest New File through IRIS Pipeline</h3>
    <form action="/api/upload" method="post" enctype="multipart/form-data">
      <input type="file" name="file" required><br>
      <button type="submit">Upload & Process</button>
    </form>
  </div>

  <h2>Stored Objects & Manifests</h2>
  <div id="manifests-table"></div>

  <script>
    const manifests = %s;
    const tableDiv = document.getElementById("manifests-table");
    if (!manifests || manifests.length === 0) {
      tableDiv.innerHTML = "<p style='color: var(--text-muted);'>No objects stored yet. Upload a file above.</p>";
    } else {
      let html = "<table><thead><tr><th>ID</th><th>File Name</th><th>Format / MIME</th><th>Codec</th><th>Original</th><th>Compressed</th><th>Chunks</th><th>Action</th></tr></thead><tbody>";
      for (const m of manifests) {
        let badgeClass = "badge";
        if (m.codec_id === "OPENZL") badgeClass += " badge-openzl";
        if (m.codec_id === "AVIF") badgeClass += " badge-avif";
        if (m.codec_id === "AV1") badgeClass += " badge-av1";

        html += '<tr>' +
          '<td><code>' + m.id.substring(0, 16) + '...</code></td>' +
          '<td><strong>' + m.file_name + '</strong></td>' +
          '<td>' + m.original_format + ' (' + m.original_mime + ')</td>' +
          '<td><span class="' + badgeClass + '">' + m.codec_id + '</span></td>' +
          '<td>' + (m.original_size / 1024).toFixed(1) + ' KB</td>' +
          '<td>' + (m.total_compressed_size / 1024).toFixed(1) + ' KB (' + m.compression_ratio_percent.toFixed(1) + '%%)</td>' +
          '<td>' + (m.chunks ? m.chunks.length : 0) + '</td>' +
          '<td><a class="btn-ret" href="/api/retrieve/' + m.id + '">Retrieve</a></td>' +
          '</tr>';
      }
      html += "</tbody></table>";
      tableDiv.innerHTML = html;
    }
  </script>
</body>
</html>`, string(manifestsJSON))

	_, _ = w.Write([]byte(html))
}
