package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const defaultFFmpegTimeout = 45 * time.Second

// ErrFFmpegUnavailable indicates external ffmpeg/ffprobe binaries are absent on this host (DEF-007).
var ErrFFmpegUnavailable = errors.New("external ffmpeg/ffprobe binaries unavailable on PATH (see DEF-007)")

// FFmpegToolPaths holds resolved executable paths for FFV1/x265/x264 lossless probing.
type FFmpegToolPaths struct {
	FFmpeg  string
	FFprobe string
}

// ProbeFFmpegTools discovers ffmpeg and ffprobe via explicit env overrides, PATH, or Windows WinGet paths.
func ProbeFFmpegTools() FFmpegToolPaths {
	if ff := strings.TrimSpace(os.Getenv("IRIS_FFMPEG_PATH")); ff != "" {
		if fp := strings.TrimSpace(os.Getenv("IRIS_FFPROBE_PATH")); fp != "" {
			if fileExists(ff) && fileExists(fp) {
				return FFmpegToolPaths{FFmpeg: ff, FFprobe: fp}
			}
		}
	}

	ff, err1 := exec.LookPath("ffmpeg")
	fp, err2 := exec.LookPath("ffprobe")
	if err1 == nil && err2 == nil {
		return FFmpegToolPaths{FFmpeg: ff, FFprobe: fp}
	}

	if runtime.GOOS == "windows" {
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			linksFF := filepath.Join(localApp, "Microsoft", "WinGet", "Links", "ffmpeg.exe")
			linksFP := filepath.Join(localApp, "Microsoft", "WinGet", "Links", "ffprobe.exe")
			if fileExists(linksFF) && fileExists(linksFP) {
				return FFmpegToolPaths{FFmpeg: linksFF, FFprobe: linksFP}
			}
			pattern := filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "Gyan.FFmpeg*", "*", "bin", "ffmpeg.exe")
			matches, _ := filepath.Glob(pattern)
			for _, ffPath := range matches {
				fpPath := filepath.Join(filepath.Dir(ffPath), "ffprobe.exe")
				if fileExists(ffPath) && fileExists(fpPath) {
					return FFmpegToolPaths{FFmpeg: ffPath, FFprobe: fpPath}
				}
			}
		}
	}

	return FFmpegToolPaths{}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// Available reports whether both ffmpeg and ffprobe executables exist on host.
func (p FFmpegToolPaths) Available() bool {
	return p.FFmpeg != "" && p.FFprobe != ""
}

// CompressRawWithFFmpeg encodes tight packed raw pixel bytes using FFV1, libx265 lossless, or libx264 lossless.
func (p FFmpegToolPaths) CompressRawWithFFmpeg(ctx context.Context, codecName string, l RawVideoLayout, tightPixels []byte) ([]byte, string, error) {
	if !p.Available() {
		return nil, "", ErrFFmpegUnavailable
	}
	encCodec, extraArgs, err := mapV2FFmpegCodec(codecName)
	if err != nil {
		return nil, "", err
	}

	workDir, err := os.MkdirTemp("", "iris-v2-enc-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(workDir)

	inPath := filepath.Join(workDir, "pixels.raw")
	outPath := filepath.Join(workDir, "encoded.mkv")
	if err := os.WriteFile(inPath, tightPixels, 0o600); err != nil {
		return nil, "", err
	}

	args := []string{
		"-y", "-f", "rawvideo",
		"-pix_fmt", l.PixelFormat,
		"-s:v", fmt.Sprintf("%dx%d", l.Width, l.Height),
		"-r", "30",
		"-i", inPath,
		"-c:v", encCodec,
	}
	args = append(args, extraArgs...)
	args = append(args, outPath)

	runCtx, cancel := context.WithTimeout(ctx, defaultFFmpegTimeout)
	defer cancel()
	if out, err := exec.CommandContext(runCtx, p.FFmpeg, args...).CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("ffmpeg %s encode failed: %w (%s)", encCodec, err, string(out))
	}

	b, err := os.ReadFile(outPath)
	if err != nil {
		return nil, "", err
	}
	return b, "ffmpeg-" + encCodec, nil
}

// DecompressRawWithFFmpeg decodes lossless FFmpeg container bytes back into tight raw pixels.
func (p FFmpegToolPaths) DecompressRawWithFFmpeg(ctx context.Context, codecName string, l RawVideoLayout, encoded []byte, expectedTightSize int64) ([]byte, error) {
	if !p.Available() {
		return nil, ErrFFmpegUnavailable
	}
	if _, _, err := mapV2FFmpegCodec(codecName); err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", "iris-v2-dec-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	inPath := filepath.Join(workDir, "encoded.mkv")
	outPath := filepath.Join(workDir, "decoded.raw")
	if err := os.WriteFile(inPath, encoded, 0o600); err != nil {
		return nil, err
	}

	args := []string{
		"-y", "-i", inPath,
		"-f", "rawvideo",
		"-pix_fmt", l.PixelFormat,
		outPath,
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultFFmpegTimeout)
	defer cancel()
	if out, err := exec.CommandContext(runCtx, p.FFmpeg, args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg decode %s failed: %w (%s)", codecName, err, string(out))
	}

	b, err := os.ReadFile(outPath)
	if err != nil {
		return nil, err
	}
	if expectedTightSize > 0 && int64(len(b)) != expectedTightSize {
		return nil, fmt.Errorf("ffmpeg decoded tight pixels length %d != expected %d", len(b), expectedTightSize)
	}
	_ = bytes.TrimSpace(nil)
	return b, nil
}

func mapV2FFmpegCodec(name string) (string, []string, error) {
	switch name {
	case CodecV2RawFFV1:
		return "ffv1", []string{"-level", "3"}, nil
	case CodecV2RawX265:
		return "libx265", []string{"-x265-params", "lossless=1"}, nil
	case CodecV2RawX264:
		return "libx264", []string{"-qp", "0"}, nil
	default:
		return "", nil, fmt.Errorf("unsupported V2 ffmpeg codec %q", name)
	}
}

