package foxcm

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os/exec"
	"strings"
)

// videoMeta is the subset of ffprobe output needed for the upload policy.
type videoMeta struct {
	DurationSec float64
	Width       int
	Height      int
}

type ffprobeOutput struct {
	Streams []struct {
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Duration string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// probeVideoMeta inspects a staged video with ffprobe. It also succeeds when
// ffprobe is unavailable so deployments without the optional binary keep
// accepting uploads; callers treat that as "metadata unknown".
func probeVideoMeta(ctx context.Context, path string) (videoMeta, error) {
	binary, err := exec.LookPath("ffprobe")
	if err != nil {
		return videoMeta{}, err
	}
	cmd := exec.CommandContext(ctx, binary, "-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height,duration:format=duration",
		"-of", "json", path)
	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && len(exitErr.Stderr) > 0 {
			return videoMeta{}, fmt.Errorf("ffprobe 执行失败: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return videoMeta{}, err
	}
	var parsed ffprobeOutput
	if err := json.Unmarshal(output, &parsed); err != nil {
		return videoMeta{}, fmt.Errorf("解析 ffprobe 输出失败: %w", err)
	}
	meta := videoMeta{}
	if len(parsed.Streams) > 0 {
		meta.Width = parsed.Streams[0].Width
		meta.Height = parsed.Streams[0].Height
	}
	for _, raw := range []string{parsed.Format.Duration, firstStreamDuration(parsed)} {
		if raw == "" || raw == "N/A" {
			continue
		}
		var duration float64
		if _, err := fmt.Sscanf(raw, "%g", &duration); err == nil && duration > 0 && !math.IsInf(duration, 0) && !math.IsNaN(duration) {
			meta.DurationSec = duration
			break
		}
	}
	if meta.Width <= 0 || meta.Height <= 0 {
		if meta.DurationSec <= 0 {
			return videoMeta{}, fmt.Errorf("ffprobe 未返回有效视频流信息")
		}
	}
	return meta, nil
}

func firstStreamDuration(parsed ffprobeOutput) string {
	if len(parsed.Streams) == 0 {
		return ""
	}
	return parsed.Streams[0].Duration
}

// LimitViolation reports a human-readable reason when the media exceeds the
// configured maximums. Portrait videos are compared with their long side as
// width so 1080x1920 and 1920x1080 share the same effective resolution.
func (c ModerationConfig) LimitViolation(meta videoMeta) string {
	width, height := meta.Width, meta.Height
	if height > width {
		width, height = height, width
	}
	if c.MaxDurationSec > 0 && meta.DurationSec > float64(c.MaxDurationSec)+0.5 {
		minutes := int(meta.DurationSec) / 60
		seconds := int(meta.DurationSec) % 60
		limitMin := c.MaxDurationSec / 60
		limitSec := c.MaxDurationSec % 60
		return fmt.Sprintf("视频时长 %d 分 %d 秒超过本站上限 %d 分 %d 秒", minutes, seconds, limitMin, limitSec)
	}
	if width > 0 && height > 0 {
		if (c.MaxWidth > 0 && width > c.MaxWidth) || (c.MaxHeight > 0 && height > c.MaxHeight) {
			return fmt.Sprintf("视频分辨率 %dx%d 超过本站上限 %dx%d", width, height, c.MaxWidth, c.MaxHeight)
		}
	}
	return ""
}

// inspectUploadMedia probes the staged file and enforces the moderation
// limits. Probing failures are logged and skipped so an unavailable ffprobe
// never blocks publishing.
func (a *App) inspectUploadMedia(ctx context.Context, p *pendingUpload) error {
	meta, err := probeVideoMeta(ctx, p.VideoPath)
	if err != nil {
		log.Printf("跳过视频元数据探测（%s）: %v", p.VideoFilename, err)
		return nil
	}
	cfg := a.store.Config().Moderation
	if reason := cfg.LimitViolation(meta); reason != "" {
		return newUploadError(413, reason)
	}
	p.DurationSec = meta.DurationSec
	p.Width = meta.Width
	p.Height = meta.Height
	return nil
}
