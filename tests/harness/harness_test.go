package harness_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"iris/internal/engines/text"
	videngine "iris/internal/engines/video"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type corpusManifest struct {
	Version  string          `json:"version"`
	Fixtures []corpusFixture `json:"fixtures"`
}

type corpusFixture struct {
	Name             string `json:"name"`
	Format           string `json:"format"`
	SHA256           string `json:"sha256"`
	SizeBytes        int64  `json:"size_bytes"`
	License          string `json:"license"`
	ExpectedBehavior string `json:"expected_behavior"`
}

var requiredHarnessDocs = []string{
	"AGENTS.md",
	"docs/status/STATUS.md",
	"docs/architecture/constraints.md",
	"docs/architecture/overview.md",
	"docs/architecture/component-ownership.md",
	"docs/architecture/data-model.md",
	"docs/architecture/interfaces.md",
	"docs/architecture/representation-lifecycle.md",
	"docs/decisions/DEFECTS.md",
	"docs/plan/M00.md",
	"docs/plan/M01.md",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", wd)
		}
		dir = parent
	}
}

func validateHarness(root string) error {
	for _, rel := range requiredHarnessDocs {
		p := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("missing required harness document %s: %w", rel, err)
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			return fmt.Errorf("harness document %s is empty", rel)
		}
	}

	// Ensure obsolete prototype spec stays removed (DEF-001).
	stalePath := filepath.Join(root, "docs", "PIPELINE_SPEC.md")
	if _, err := os.Stat(stalePath); err == nil {
		return fmt.Errorf("obsolete prototype artifact %s still exists", stalePath)
	}

	// Verify AGENTS.md preserves core permanent constraints.
	agentsBytes, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		return err
	}
	agentsText := string(agentsBytes)
	for _, needle := range []string{"SHA256(original_bytes) == SHA256(reconstructed_bytes)", "Text", "Image", "Video"} {
		if !strings.Contains(agentsText, needle) {
			return fmt.Errorf("AGENTS.md missing permanent constraint marker %q", needle)
		}
	}

	// Secret hygiene check across source directories.
	secretPatterns := []string{
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----",
		"AKIAIOSFODNN7EXAMPLE",
	}
	for _, scanDir := range []string{"cmd", "internal", "web/src", "deployments"} {
		absDir := filepath.Join(root, filepath.FromSlash(scanDir))
		if _, err := os.Stat(absDir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return werr
			}
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			content := string(b)
			for _, pat := range secretPatterns {
				if strings.Contains(content, pat) {
					return fmt.Errorf("forbidden secret pattern %q found in %s", pat, path)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	// Validate golden corpus manifest & fixture checksums.
	corpusPath := filepath.Join(root, "tests", "fixtures", "corpus_manifest.json")
	rawCorpus, err := os.ReadFile(corpusPath)
	if err != nil {
		return fmt.Errorf("read corpus manifest: %w", err)
	}
	var cm corpusManifest
	if err := json.Unmarshal(rawCorpus, &cm); err != nil {
		return fmt.Errorf("parse corpus manifest: %w", err)
	}
	if cm.Version == "" || len(cm.Fixtures) == 0 {
		return fmt.Errorf("corpus manifest must specify version and at least one fixture")
	}
	for _, fx := range cm.Fixtures {
		if fx.Name == "" || fx.Format == "" || fx.SHA256 == "" || fx.License == "" || fx.ExpectedBehavior == "" {
			return fmt.Errorf("corpus fixture missing required metadata: %+v", fx)
		}
		fxPath := filepath.Join(root, "tests", "fixtures", fx.Name)
		fxData, err := os.ReadFile(fxPath)
		if err != nil {
			return fmt.Errorf("read fixture %s: %w", fx.Name, err)
		}
		if int64(len(fxData)) != fx.SizeBytes {
			return fmt.Errorf("fixture %s size mismatch: got %d, want %d", fx.Name, len(fxData), fx.SizeBytes)
		}
		sum := sha256.Sum256(fxData)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != fx.SHA256 {
			return fmt.Errorf("fixture %s sha256 mismatch: got %s, want %s", fx.Name, gotSHA, fx.SHA256)
		}
	}

	return nil
}

func TestRepositoryHarnessAndCorpus(t *testing.T) {
	root := repoRoot(t)
	if err := validateHarness(root); err != nil {
		t.Fatalf("harness validation failed: %v", err)
	}
}

func TestSeededArchitecturalViolationIsDetected(t *testing.T) {
	tmp := t.TempDir()

	// Populate minimal valid harness layout inside temp dir
	for _, rel := range requiredHarnessDocs {
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "placeholder"
		if rel == "AGENTS.md" {
			content = "SHA256(original_bytes) == SHA256(reconstructed_bytes) Text Image Video"
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fixDir := filepath.Join(tmp, "tests", "fixtures")
	if err := os.MkdirAll(fixDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixDir, "a.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("abc"))
	validCM := fmt.Sprintf(`{"version":"1.0","fixtures":[{"name":"a.txt","format":"txt","sha256":"%s","size_bytes":3,"license":"mit","expected_behavior":"exact"}]}`, hex.EncodeToString(sum[:]))
	if err := os.WriteFile(filepath.Join(fixDir, "corpus_manifest.json"), []byte(validCM), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := validateHarness(tmp); err != nil {
		t.Fatalf("expected valid temp harness to pass, got %v", err)
	}

	// Seed violation 1: remove constraints.md
	if err := os.Remove(filepath.Join(tmp, "docs", "architecture", "constraints.md")); err != nil {
		t.Fatal(err)
	}
	if err := validateHarness(tmp); err == nil {
		t.Fatal("expected missing constraints.md violation to fail validation")
	}

	// Restore constraints.md, seed violation 2: tamper with fixture bytes
	if err := os.WriteFile(filepath.Join(tmp, "docs", "architecture", "constraints.md"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixDir, "a.txt"), []byte("abd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateHarness(tmp); err == nil {
		t.Fatal("expected tampered fixture SHA-256 violation to fail validation")
	}
}

// TestMandatoryThreeEnginesImplemented enforces that independent Text, Image, and Video engines
// all implement real reversible compression and decompression (never passthrough-only).
func TestMandatoryThreeEnginesImplemented(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())

	engines := []struct {
		name    string
		eng     contract.Engine
		payload []byte
	}{
		{
			name:    "text",
			eng:     text.New(codecs),
			payload: bytes.Repeat([]byte("iris text engine line\n"), 200),
		},
		{
			name:    "image",
			eng:     imgengine.New(codecs),
			payload: append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 400)...),
		},
		{
			name:    "video",
			eng:     videngine.New(codecs),
			payload: append([]byte{'R', 'I', 'F', 'F', 0x00, 0x20, 0x00, 0x00, 'A', 'V', 'I', ' '}, bytes.Repeat([]byte("frame-data"), 300)...),
		},
	}

	ctx := context.Background()
	for _, tc := range engines {
		t.Run(tc.name, func(t *testing.T) {
			if tc.eng.Name() != tc.name {
				t.Fatalf("engine name got %q, want %q", tc.eng.Name(), tc.name)
			}
			var comp bytes.Buffer
			stage, err := tc.eng.Compress(ctx, contract.CandidateSpec{Engine: tc.name, Codec: "zstd", Level: "fast"}, bytes.NewReader(tc.payload), &comp, contract.ResourceBudget{})
			if err != nil {
				t.Fatalf("engine %s Compress failed: %v", tc.name, err)
			}
			if comp.Len() >= len(tc.payload) {
				t.Fatalf("engine %s did not compress repetitive valid input (not real compression)", tc.name)
			}
			var out bytes.Buffer
			if err := tc.eng.Decompress(ctx, stage.Codec, bytes.NewReader(comp.Bytes()), &out, contract.DecodeLimits{MaxDecompressedBytes: int64(len(tc.payload))}); err != nil {
				t.Fatalf("engine %s Decompress failed: %v", tc.name, err)
			}
			if !bytes.Equal(out.Bytes(), tc.payload) {
				t.Fatalf("engine %s round-trip mismatch", tc.name)
			}
		})
	}
}

// TestEngineAndCodecCredentialIsolation mechanically enforces DEF-008 boundary ownership:
// engines and codecs receive bounded io.Reader/io.Writer streams ONLY and never import
// ObjectStore cloud credentials, SQLite catalog handles, or HMAC manifest keys.
func TestEngineAndCodecCredentialIsolation(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	forbidden := []string{
		"iris/internal/storage",
		"iris/internal/catalog",
		"database/sql",
		"github.com/minio/",
		"crypto/hmac",
	}

	for _, relDir := range []string{"internal/engines", "internal/compression"} {
		absDir := filepath.Join(root, filepath.FromSlash(relDir))
		err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return werr
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				val := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if val == bad || strings.HasPrefix(val, bad) {
						t.Errorf("credential/ownership boundary violation in %s: forbidden import %q", path, val)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", relDir, err)
		}
	}
}

