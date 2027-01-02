package foxcm

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const ffmpegCoverTimeout = 45 * time.Second

func lookupFFmpeg(name string) (string, error) {
	return exec.LookPath(name)
}

func runFFmpegCommand(ctx context.Context, executable string, args ...string) error {
	cmd := exec.CommandContext(ctx, executable, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		return err
	}
	return nil
}

// resolveFFmpeg locates FFmpeg in PATH. The lookup is performed per request so
// the upload form and the publishing step always agree on availability.
func (a *App) resolveFFmpeg() (string, error) {
	lookPath := a.ffmpegLookPath
	if lookPath == nil {
		lookPath = lookupFFmpeg
	}
	path, err := lookPath("ffmpeg")
	if err != nil {
		return "", err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", exec.ErrNotFound
	}
	return path, nil
}

func (a *App) ffmpegAvailable() bool {
	_, err := a.resolveFFmpeg()
	return err == nil
}

// generateUploadCover extracts the first frame of the staged video as a JPEG.
// It is only called when no cover was supplied and FFmpeg is present in PATH.
func (a *App) generateUploadCover(ctx context.Context, p *pendingUpload) error {
	ffmpegPath, err := a.resolveFFmpeg()
	if err != nil {
		return newUploadError(http.StatusBadRequest, "当前服务器未检测到 FFmpeg，请上传视频封面图片")
	}
	if p.VideoPath == "" {
		return newUploadError(http.StatusBadRequest, "上传视频尚未准备完成")
	}
	dst := filepath.Join(a.uploadDir(p.ID), "cover.jpg")
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		log.Printf("清理自动封面临时文件失败: %v", err)
		return newUploadError(http.StatusInternalServerError, "准备自动生成封面失败，请稍后重试")
	}

	runCtx, cancel := context.WithTimeout(ctx, ffmpegCoverTimeout)
	defer cancel()
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", p.VideoPath, "-frames:v", "1", "-q:v", "3", dst,
	}
	run := a.ffmpegRun
	if run == nil {
		run = runFFmpegCommand
	}
	if err := run(runCtx, ffmpegPath, args...); err != nil {
		_ = os.Remove(dst)
		log.Printf("FFmpeg 自动生成封面失败: %v", err)
		return newUploadError(http.StatusBadGateway, "FFmpeg 自动生成视频封面失败，请重新上传并手动选择封面图片")
	}

	info, err := os.Stat(dst)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxCoverSize {
		_ = os.Remove(dst)
		log.Printf("FFmpeg 自动生成封面文件无效或超过大小限制: %v", err)
		return newUploadError(http.StatusBadGateway, "FFmpeg 自动生成视频封面失败，请重新上传并手动选择封面图片")
	}
	coverFile, err := os.Open(dst)
	if err != nil {
		_ = os.Remove(dst)
		return newUploadError(http.StatusBadGateway, "FFmpeg 自动生成视频封面失败，请重新上传并手动选择封面图片")
	}
	validateErr := validateImageFile(coverFile, "jpg")
	_ = coverFile.Close()
	if validateErr != nil {
		_ = os.Remove(dst)
		log.Printf("FFmpeg 自动生成的封面不是有效 JPEG: %v", validateErr)
		return newUploadError(http.StatusBadGateway, "FFmpeg 自动生成视频封面失败，请重新上传并手动选择封面图片")
	}

	p.CoverFilename = p.UUID + "_cover.jpg"
	p.CoverExt = "jpg"
	p.CoverPath = dst
	p.CoverSize = info.Size()
	return nil
}
