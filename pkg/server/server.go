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

	// Limit multipart memory buffer to 32 MB
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		// Fallback to body streaming if not multipart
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
  <title>IRIS Storage Pipeline</title>
  <style>
    :root {
      --bg: #0b1120;
      --card-bg: #1e293b;
      --border: #334155;
      --primary: #38bdf8;
      --accent: #818cf8;
      --success: #34d399;
      --warning: #fbbf24;
      --text: #f8fafc;
      --text-muted: #94a3b8;
    }
    * { box-sizing: border-box; }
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
      margin-bottom: 24px;
    }
    .stage-card {
      background: var(--card-bg);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 14px;
      text-align: center;
    }
    .stage-num { font-weight: bold; color: var(--accent); font-size: 0.85rem; }
    .stage-title { font-weight: 600; margin: 6px 0; font-size: 0.95rem; }
    .stage-desc { font-size: 0.78rem; color: var(--text-muted); }

    .upload-box {
      background: var(--card-bg);
      border: 2px dashed var(--border);
      border-radius: 8px;
      padding: 24px;
      text-align: center;
      margin-bottom: 24px;
      transition: border-color 0.2s;
    }
    .upload-box:hover { border-color: var(--primary); }
    input[type="file"] { margin: 12px 0; color: var(--text-muted); }
    button.btn-primary {
      background: var(--primary);
      color: #0f172a;
      border: none;
      font-weight: 600;
      padding: 10px 24px;
      border-radius: 6px;
      cursor: pointer;
      font-size: 0.95rem;
    }
    button.btn-primary:hover { opacity: 0.9; }
    button.btn-primary:disabled { opacity: 0.5; cursor: not-allowed; }

    #result-banner {
      display: none;
      background: #064e3b;
      border: 1px solid var(--success);
      border-radius: 8px;
      padding: 16px 20px;
      margin-bottom: 24px;
      animation: fadeIn 0.3s ease;
    }
    .stats-row {
      display: grid;
      grid-template-columns: repeat(4, 1fr);
      gap: 12px;
      margin-top: 12px;
    }
    .stat-pill {
      background: rgba(15, 23, 42, 0.6);
      border: 1px solid rgba(255, 255, 255, 0.1);
      border-radius: 6px;
      padding: 10px;
      text-align: center;
    }
    .stat-label { font-size: 0.75rem; color: var(--text-muted); text-transform: uppercase; }
    .stat-val { font-size: 1.1rem; font-weight: 700; color: var(--text); margin-top: 4px; }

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
    th { background: #111e38; color: var(--text-muted); font-size: 0.8rem; text-transform: uppercase; }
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
    a.btn-ret {
      background: rgba(56, 189, 248, 0.15);
      border: 1px solid var(--primary);
      color: var(--primary);
      text-decoration: none;
      padding: 4px 10px;
      border-radius: 4px;
      font-size: 0.85rem;
      font-weight: 600;
    }
    a.btn-ret:hover { background: var(--primary); color: #0f172a; }
    @keyframes fadeIn { from { opacity: 0; transform: translateY(-8px); } to { opacity: 1; transform: translateY(0); } }
  </style>
</head>
<body>
  <div class="header">
    <div>
      <h1>IRIS Storage Pipeline</h1>
      <div class="subtitle">Compression-First Bounded Streaming & Content-Addressed Storage</div>
    </div>
  </div>

  <div class="pipeline-grid">
    <div class="stage-card">
      <div class="stage-num">01</div>
      <div class="stage-title">File Upload</div>
      <div class="stage-desc">Streaming ingestion</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">02</div>
      <div class="stage-title">File Scanner</div>
      <div class="stage-desc">Magic bytes sniffing</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">03</div>
      <div class="stage-title">Compression Router</div>
      <div class="stage-desc">OpenZL / AVIF / AV1</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">04</div>
      <div class="stage-title">Compression Engine</div>
      <div class="stage-desc">Progressive ring buffer</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">05</div>
      <div class="stage-title">Storage Chunker</div>
      <div class="stage-desc">AV1 GOP/sync aligned</div>
    </div>
    <div class="stage-card">
      <div class="stage-num">06</div>
      <div class="stage-title">Cloud Storage</div>
      <div class="stage-desc">Content-addressed CAS</div>
    </div>
  </div>

  <div class="upload-box">
    <h3 style="margin-top:0;">Upload & Process File</h3>
    <form id="uploadForm">
      <input type="file" id="fileInput" name="file" required><br>
      <button type="submit" id="uploadBtn" class="btn-primary">Upload & Compress</button>
      <span id="spinner" style="display:none; margin-left: 10px; color: var(--primary);">Processing pipeline...</span>
    </form>
  </div>

  <div id="result-banner">
    <h3 style="margin: 0; color: var(--success);" id="banner-title">Upload & Compression Successful!</h3>
    <p id="banner-desc" style="margin: 6px 0 0 0; font-size: 0.9rem; color: #e2e8f0;"></p>
    <div class="stats-row">
      <div class="stat-pill">
        <div class="stat-label">Original Size</div>
        <div class="stat-val" id="stat-orig">-</div>
      </div>
      <div class="stat-pill">
        <div class="stat-label">Compressed Size</div>
        <div class="stat-val" id="stat-comp">-</div>
      </div>
      <div class="stat-pill">
        <div class="stat-label">Savings Ratio</div>
        <div class="stat-val" id="stat-ratio">-</div>
      </div>
      <div class="stat-pill">
        <div class="stat-label">Storage Chunks</div>
        <div class="stat-val" id="stat-chunks">-</div>
      </div>
    </div>
  </div>

  <h2>Stored Objects & Manifests</h2>
  <div id="manifests-table"></div>

  <script>
    let manifests = %s || [];

    function formatBytes(bytes) {
      if (bytes === 0) return '0 B';
      const k = 1024;
      const sizes = ['B', 'KB', 'MB', 'GB'];
      const i = Math.floor(Math.log(bytes) / Math.log(k));
      return (bytes / Math.pow(k, i)).toFixed(2) + ' ' + sizes[i];
    }

    function renderTable() {
      const tableDiv = document.getElementById("manifests-table");
      if (!manifests || manifests.length === 0) {
        tableDiv.innerHTML = "<p style='color: var(--text-muted);'>No objects stored yet. Upload a file above.</p>";
        return;
      }
      let html = "<table><thead><tr><th>Ticket ID</th><th>File Name</th><th>Format</th><th>Codec</th><th>Original</th><th>Compressed</th><th>Savings</th><th>Chunks</th><th>Action</th></tr></thead><tbody>";
      for (const m of manifests) {
        let badgeClass = "badge";
        if (m.codec_id === "OPENZL") badgeClass += " badge-openzl";
        if (m.codec_id === "AVIF") badgeClass += " badge-avif";
        if (m.codec_id === "AV1") badgeClass += " badge-av1";

        let savingsColor = m.compression_ratio_percent >= 0 ? "var(--success)" : "var(--warning)";

        html += '<tr>' +
          '<td><code>' + m.id.substring(0, 16) + '...</code></td>' +
          '<td><strong>' + m.file_name + '</strong></td>' +
          '<td>' + (m.original_format || 'unknown') + '</td>' +
          '<td><span class="' + badgeClass + '">' + m.codec_id + '</span></td>' +
          '<td>' + formatBytes(m.original_size) + '</td>' +
          '<td>' + formatBytes(m.total_compressed_size) + '</td>' +
          '<td style="color:' + savingsColor + '; font-weight:600;">' + m.compression_ratio_percent.toFixed(2) + '%%</td>' +
          '<td>' + (m.chunks ? m.chunks.length : 0) + '</td>' +
          '<td><a class="btn-ret" href="/api/retrieve/' + m.id + '">Download</a></td>' +
          '</tr>';
      }
      html += "</tbody></table>";
      tableDiv.innerHTML = html;
    }

    renderTable();

    document.getElementById("uploadForm").addEventListener("submit", async function(e) {
      e.preventDefault();
      const fileInput = document.getElementById("fileInput");
      if (!fileInput.files || fileInput.files.length === 0) return;

      const btn = document.getElementById("uploadBtn");
      const spinner = document.getElementById("spinner");
      btn.disabled = true;
      spinner.style.display = "inline";

      const formData = new FormData();
      formData.append("file", fileInput.files[0]);

      try {
        const resp = await fetch("/api/upload", {
          method: "POST",
          body: formData
        });
        if (!resp.ok) {
          const errText = await resp.text();
          alert("Upload failed: " + errText);
          return;
        }

        const data = await resp.json();
        const m = data.manifest;

        // Show clean stats banner
        document.getElementById("banner-title").innerText = "Pipeline Ingestion Complete!";
        document.getElementById("banner-desc").innerText = 
          "Processed " + m.file_name + " via " + data.route_decision.codec_id + " in " + data.duration_ms + " ms (" + data.route_decision.reason + ")";
        document.getElementById("stat-orig").innerText = formatBytes(m.original_size);
        document.getElementById("stat-comp").innerText = formatBytes(m.total_compressed_size);
        document.getElementById("stat-ratio").innerText = m.compression_ratio_percent.toFixed(2) + "%%";
        document.getElementById("stat-chunks").innerText = m.chunks.length + " chunks";

        document.getElementById("result-banner").style.display = "block";

        // Refresh manifests list
        const mResp = await fetch("/api/manifests");
        manifests = await mResp.json();
        renderTable();
        fileInput.value = "";
      } catch (err) {
        alert("Upload error: " + err.message);
      } finally {
        btn.disabled = false;
        spinner.style.display = "none";
      }
    });
  </script>
</body>
</html>`, string(manifestsJSON))

	_, _ = w.Write([]byte(html))
}
