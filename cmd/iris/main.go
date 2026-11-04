package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"iris/pkg/codec"
	"iris/pkg/pipeline"
	"iris/pkg/retrieval"
	"iris/pkg/server"
	"iris/pkg/storage"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
)

const version = "1.0.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	storageDir := os.Getenv("IRIS_STORAGE_DIR")
	if storageDir == "" {
		storageDir = ".iris_storage"
	}

	store, err := storage.NewDiskCAS(storageDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error initializing storage (%s): %v\n", storageDir, err)
		os.Exit(1)
	}

	ctx := context.Background()

	switch os.Args[1] {
	case "upload":
		handleUploadCmd(ctx, store, os.Args[2:])
	case "retrieve":
		handleRetrieveCmd(ctx, store, os.Args[2:])
	case "inspect":
		handleInspectCmd(ctx, store, os.Args[2:])
	case "list":
		handleListCmd(ctx, store)
	case "serve":
		handleServeCmd(store, os.Args[2:])
	case "version", "--version", "-v":
		fmt.Printf("IRIS Pipeline Engine v%s\n", version)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`IRIS - Compression-First Content-Addressed Storage Pipeline (v%s)

Usage:
  iris <command> [arguments]

Commands:
  upload <file>                 Ingest a file through the 6-stage compression pipeline
  retrieve <manifest_id> [out]  Reassemble and decompress file from cloud/CAS storage
  inspect <manifest_id>         Inspect detailed chunk breakdown and media sync boundaries
  list                          List all stored manifests in storage
  serve [--port 8080]           Start HTTP REST API and interactive web dashboard
  version                       Show version information

Pipeline Stages:
  01 File Upload       Original file enters IRIS
  02 File Scanner      Identifies format, signatures, and media metadata
  03 Compression Router Selects OpenZL, AVIF, or AV1 based on modality
  04 Compression Engine Progressive encoding with bounded ring buffers
  05 Storage Chunker   Segments bitstream (AV1 GOP/keyframe aligned) into objects
  06 Cloud Storage     Stores content-addressed chunks (CAS) and manifest

`, version)
}

func handleUploadCmd(ctx context.Context, store storage.ObjectStore, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: iris upload <file_path>")
		os.Exit(1)
	}

	filePath := args[0]
	file, err := os.Open(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed opening file %s: %v\n", filePath, err)
		os.Exit(1)
	}
	defer file.Close()

	fileName := filepath.Base(filePath)
	fmt.Printf("[01 File Upload] Processing file: %s\n", fileName)

	// Initialize 6-stage pipeline with 2 MiB bounded buffer
	p := pipeline.NewPipeline(store, 2*1024*1024)

	res, err := p.Ingest(ctx, fileName, file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\nPipeline execution error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("\n=== IRIS Pipeline Execution Succeeded ===")
	fmt.Printf("02 File Scanner:       %s (MIME: %s, Sig: %s)\n", res.ScannedMeta.Format, res.ScannedMeta.MIMEType, res.ScannedMeta.Signature)
	fmt.Printf("03 Compression Router: Selected %s (%s)\n", res.RouteDecision.CodecID, res.RouteDecision.Reason)
	fmt.Printf("04 Compression Engine: Progressive bounded buffer encoding (%d ms)\n", res.DurationMs)
	fmt.Printf("05 Storage Chunker:    Generated %d chunks (GOP/Boundary aligned)\n", len(res.Manifest.Chunks))
	fmt.Printf("06 Cloud Storage:      Chunks stored in CAS (%d deduplicated)\n", res.DedupChunkCount)
	fmt.Printf("\nOriginal Size:         %d bytes (%.2f KiB)\n", res.Manifest.OriginalSize, float64(res.Manifest.OriginalSize)/1024.0)
	fmt.Printf("Compressed Size:       %d bytes (%.2f KiB)\n", res.Manifest.TotalCompressed, float64(res.Manifest.TotalCompressed)/1024.0)
	fmt.Printf("Storage Savings:       %.2f%%\n", res.Manifest.CompressionRatio)
	fmt.Printf("Manifest ID:           %s\n", res.Manifest.ID)
	fmt.Printf("\nTo retrieve:  iris retrieve %s <output_path>\n", res.Manifest.ID)
	fmt.Printf("To inspect:   iris inspect %s\n", res.Manifest.ID)
}

func handleRetrieveCmd(ctx context.Context, store storage.ObjectStore, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: iris retrieve <manifest_id> [output_file]")
		os.Exit(1)
	}

	manifestID := args[0]
	var outWriter io.Writer = os.Stdout
	var outFile *os.File

	if len(args) >= 2 {
		destPath := args[1]
		f, err := os.Create(destPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed creating output file %s: %v\n", destPath, err)
			os.Exit(1)
		}
		defer f.Close()
		outFile = f
		outWriter = f
		fmt.Printf("[Retrieval Flow] Cloud Storage -> Reassemble -> Decompress -> %s\n", destPath)
	}

	reg := codec.NewDefaultRegistry()
	retriever := retrieval.NewRetrievalEngine(store, reg)

	manifest, err := retriever.Retrieve(ctx, manifestID, outWriter)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Retrieval failed: %v\n", err)
		os.Exit(1)
	}

	if outFile != nil {
		fmt.Printf("Successfully reconstructed: %s (%d bytes, Codec: %s)\n", manifest.FileName, manifest.OriginalSize, manifest.CodecID)
	}
}

func handleInspectCmd(ctx context.Context, store storage.ObjectStore, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: iris inspect <manifest_id>")
		os.Exit(1)
	}

	manifestID := args[0]
	m, err := store.GetManifest(ctx, manifestID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Manifest error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("=================================================================\n")
	fmt.Printf("MANIFEST: %s\n", m.ID)
	fmt.Printf("=================================================================\n")
	fmt.Printf("File Name:             %s\n", m.FileName)
	fmt.Printf("MIME Type:             %s (Format: %s)\n", m.OriginalMIME, m.OriginalFormat)
	fmt.Printf("Original Size:         %d bytes\n", m.OriginalSize)
	fmt.Printf("Original Checksum:     %s\n", m.OriginalChecksum)
	fmt.Printf("Compressed Size:       %d bytes\n", m.TotalCompressed)
	fmt.Printf("Compression Ratio:     %.2f%%\n", m.CompressionRatio)
	fmt.Printf("Codec Applied:         %s\n", m.CodecID)
	fmt.Printf("Created At:            %s\n", m.CreatedAt.Format("2006-01-02 15:04:05 MST"))
	fmt.Printf("Total Chunks:          %d\n\n", len(m.Chunks))

	fmt.Println("CHUNKS BREAKDOWN:")
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "INDEX\tCHUNK ID\tOFFSET\tSIZE\tSYNC/GOP\tCHECKSUM\tEXTRA")
	for _, ch := range m.Chunks {
		syncMark := "NO"
		if ch.IsSyncBoundary {
			syncMark = "YES (SYNC)"
		}

		extra := ""
		if len(ch.Metadata) > 0 {
			var parts []string
			for k, v := range ch.Metadata {
				parts = append(parts, fmt.Sprintf("%s=%s", k, v))
			}
			extra = strings.Join(parts, ", ")
		}

		fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%s\t%s\n",
			ch.Index,
			ch.ChunkID[:min(16, len(ch.ChunkID))]+"...",
			ch.Offset,
			ch.Size,
			syncMark,
			ch.Checksum,
			extra,
		)
	}
	w.Flush()
	fmt.Println()
}

func handleListCmd(ctx context.Context, store storage.ObjectStore) {
	manifests, err := store.ListManifests(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed listing manifests: %v\n", err)
		os.Exit(1)
	}

	if len(manifests) == 0 {
		fmt.Println("No stored manifests found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MANIFEST ID\tFILE NAME\tCODEC\tORIGINAL\tCOMPRESSED\tCHUNKS\tDATE")
	for _, m := range manifests {
		fmt.Fprintf(w, "%s\t%s\t%s\t%.1f KB\t%.1f KB (%.1f%%)\t%d\t%s\n",
			m.ID,
			m.FileName,
			m.CodecID,
			float64(m.OriginalSize)/1024.0,
			float64(m.TotalCompressed)/1024.0,
			m.CompressionRatio,
			len(m.Chunks),
			m.CreatedAt.Format("2006-01-02 15:04"),
		)
	}
	w.Flush()
}

func handleServeCmd(store storage.ObjectStore, args []string) {
	serveFlags := flag.NewFlagSet("serve", flag.ExitOnError)
	port := serveFlags.Int("port", 8080, "HTTP server port")
	_ = serveFlags.Parse(args)

	srv := server.NewServer(store, *port)
	if err := srv.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Server failed: %v\n", err)
		os.Exit(1)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
