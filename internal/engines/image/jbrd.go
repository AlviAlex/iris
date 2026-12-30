package image

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iris/internal/engines/contract"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	CodecJXLJBRD        = "jxl-jbrd"
	defaultJBRDTimeout  = 45 * time.Second
	maxJBRDBufferedSize = 128 << 20
)

// ErrJBRDUnavailable indicates the external libjxl binaries (cjxl/djxl) are not provisioned on this host (DEF-007).
var ErrJBRDUnavailable = errors.New("JPEG XL JBRD binaries (cjxl/djxl) are not available on PATH (see DEF-007)")

// JBRDToolPaths configures optional explicit paths to libjxl cjxl/djxl executables.
type JBRDToolPaths struct {
	CJXL string
	DJXL string
}

// ProbeJBRDBinaries discovers cjxl and djxl via explicit overrides, PATH, or Windows WinGet package paths.
func ProbeJBRDBinaries() JBRDToolPaths {
	if c := strings.TrimSpace(os.Getenv("IRIS_CJXL_PATH")); c != "" {
		if d := strings.TrimSpace(os.Getenv("IRIS_DJXL_PATH")); d != "" {
			if fileExists(c) && fileExists(d) {
				return JBRDToolPaths{CJXL: c, DJXL: d}
			}
		}
	}

	cjxl, err1 := exec.LookPath("cjxl")
	djxl, err2 := exec.LookPath("djxl")
	if err1 == nil && err2 == nil {
		return JBRDToolPaths{CJXL: cjxl, DJXL: djxl}
	}

	if runtime.GOOS == "windows" {
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			pattern := filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "libjxl.libjxl*", "*", "bin", "cjxl.exe")
			matches, _ := filepath.Glob(pattern)
			for _, cjxlPath := range matches {
				djxlPath := filepath.Join(filepath.Dir(cjxlPath), "djxl.exe")
				if fileExists(cjxlPath) && fileExists(djxlPath) {
					return JBRDToolPaths{CJXL: cjxlPath, DJXL: djxlPath}
				}
			}
		}
	}

	return JBRDToolPaths{}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// Available returns true only when both cjxl and djxl executable paths are populated.
func (p JBRDToolPaths) Available() bool {
	return p.CJXL != "" && p.DJXL != ""
}

// Version returns a deterministic tool identifier for manifest provenance.
func (p JBRDToolPaths) Version() string {
	if !p.Available() {
		return "libjxl-unavailable"
	}
	return "libjxl-cjxl-lossless_jpeg=1"
}

// CompressJBRD encodes an eligible JPEG stream into a lossless JXL bitstream preserving JPEG reconstruction data.
// Exact SHA-256 verification happens subsequently via Shared Integrity Service before activation.
func (p JBRDToolPaths) CompressJBRD(ctx context.Context, r io.Reader, w io.Writer) error {
	if !p.Available() {
		return ErrJBRDUnavailable
	}
	workDir, err := os.MkdirTemp("", "iris-jbrd-enc-*")
	if err != nil {
		return fmt.Errorf("create jbrd temp dir: %w", err)
	}
	defer os.RemoveAll(workDir)

	inPath := filepath.Join(workDir, "input.jpg")
	outPath := filepath.Join(workDir, "output.jxl")

	inFile, err := os.Create(inPath)
	if err != nil {
		return err
	}
	n, err := io.Copy(inFile, io.LimitReader(r, maxJBRDBufferedSize+1))
	closeErr := inFile.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxJBRDBufferedSize {
		return fmt.Errorf("input JPEG exceeds JBRD max buffered limit (%d bytes)", maxJBRDBufferedSize)
	}

	rawHeader, err := os.ReadFile(inPath)
	if err != nil {
		return err
	}
	jinfo := InspectJPEG(rawHeader, true)
	if !jinfo.Valid {
		return fmt.Errorf("%w: JBRD rejected invalid/truncated JPEG: %s", contract.ErrUnsupportedVariant, jinfo.ErrorReason)
	}

	runCtx, cancel := context.WithTimeout(ctx, defaultJBRDTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, p.CJXL, inPath, outPath, "--lossless_jpeg=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: cjxl lossless_jpeg failed: %v (%s)", contract.ErrUnsupportedVariant, err, strings.TrimSpace(string(out)))
	}

	jxlFile, err := os.Open(outPath)
	if err != nil {
		return err
	}
	defer jxlFile.Close()
	_, err = io.Copy(w, jxlFile)
	return err
}

// DecompressJBRD reconstructs the original JPEG bitstream from a lossless JXL bitstream within output caps.
func (p JBRDToolPaths) DecompressJBRD(ctx context.Context, r io.Reader, w io.Writer, maxOutBytes int64) error {
	if !p.Available() {
		return ErrJBRDUnavailable
	}
	workDir, err := os.MkdirTemp("", "iris-jbrd-dec-*")
	if err != nil {
		return fmt.Errorf("create jbrd decode temp dir: %w", err)
	}
	defer os.RemoveAll(workDir)

	inPath := filepath.Join(workDir, "input.jxl")
	outPath := filepath.Join(workDir, "restored.jpg")

	inFile, err := os.Create(inPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(inFile, io.LimitReader(r, maxJBRDBufferedSize)); err != nil {
		_ = inFile.Close()
		return err
	}
	if err := inFile.Close(); err != nil {
		return err
	}

	runCtx, cancel := context.WithTimeout(ctx, defaultJBRDTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, p.DJXL, inPath, outPath, "--reconstruct_jpeg")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("djxl restore failed: %w (%s)", err, string(out))
	}

	restoredFile, err := os.Open(outPath)
	if err != nil {
		return err
	}
	defer restoredFile.Close()

	var src io.Reader = restoredFile
	if maxOutBytes > 0 {
		src = io.LimitReader(restoredFile, maxOutBytes+1)
	}
	written, err := io.Copy(w, src)
	if err != nil {
		return err
	}
	if maxOutBytes > 0 && written > maxOutBytes {
		return fmt.Errorf("JBRD decompressed output exceeded limit (%d bytes)", maxOutBytes)
	}
	return nil
}

