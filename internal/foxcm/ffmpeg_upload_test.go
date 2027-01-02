package foxcm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func loginUploadTest(t *testing.T, site *testSite) (*http.Client, map[string]string) {
	t.Helper()
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	token := site.csrf(client, "/upload")
	return client, map[string]string{
		"X-CSRF-Token": token,
		"Accept":       "application/json",
	}
}

func testCoverJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 210, G: 95, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}
	return buf.Bytes()
}

func fakeUploadVideo() []byte {
	video := append([]byte{0, 0, 0, 0x18}, []byte("ftypisom\x00\x00\x02\x00isomiso2mp41")...)
	return append(video, []byte("foxcm-cover-upload-test")...)
}

func TestUploadPageCoverRequirementFollowsFFmpegAvailability(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client, _ := loginUploadTest(t, site)
	coverTag := regexp.MustCompile(`(?s)<input[^>]+id="cover-file"[^>]*>`)

	site.app.ffmpegLookPath = func(string) (string, error) {
		return "", errors.New("ffmpeg not found")
	}
	resp, page := site.request(client, http.MethodGet, "/upload", nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload page without ffmpeg: status %d", resp.StatusCode)
	}
	tag := coverTag.FindString(page)
	if tag == "" || !strings.Contains(tag, " required") {
		t.Fatalf("cover input must be required without ffmpeg, tag=%q", tag)
	}
	if !strings.Contains(page, "未检测到 FFmpeg") || !strings.Contains(page, "必须上传封面") {
		t.Fatalf("upload page does not explain the missing ffmpeg requirement")
	}

	site.app.ffmpegLookPath = func(name string) (string, error) {
		if name != "ffmpeg" {
			return "", errors.New("unexpected executable lookup")
		}
		return "/fake/bin/ffmpeg", nil
	}
	resp, page = site.request(client, http.MethodGet, "/upload", nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload page with ffmpeg: status %d", resp.StatusCode)
	}
	tag = coverTag.FindString(page)
	if tag == "" || strings.Contains(tag, " required") {
		t.Fatalf("cover input should be optional with ffmpeg, tag=%q", tag)
	}
	if !strings.Contains(page, "自动截取") || strings.Contains(page, "必须上传封面") {
		t.Fatalf("upload page does not explain automatic cover extraction")
	}
}

func TestUploadWithoutCoverRejectedWhenFFmpegUnavailable(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client, headers := loginUploadTest(t, site)
	site.app.ffmpegLookPath = func(string) (string, error) {
		return "", errors.New("ffmpeg not found")
	}
	body, contentType := uploadMultipart(t, map[string]string{
		"title":    "没有封面也没有 FFmpeg",
		"category": DefaultCategory,
	}, nil)
	resp, raw := site.request(client, http.MethodPost, "/api/uploads", body, contentType, headers)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("upload init without cover/ffmpeg: status %d body %s", resp.StatusCode, raw)
	}
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("decode upload error: %v body %s", err, raw)
	}
	if result.OK || !strings.Contains(result.Error, "FFmpeg") || !strings.Contains(result.Error, "封面") {
		t.Fatalf("unexpected missing-cover error: %+v", result)
	}
	if got := len(site.app.store.Videos()); got != 0 {
		t.Fatalf("rejected upload created %d video records", got)
	}
	site.app.uploadsMu.Lock()
	pending := len(site.app.uploads)
	site.app.uploadsMu.Unlock()
	if pending != 0 {
		t.Fatalf("rejected upload left %d pending sessions", pending)
	}
}

func TestUploadWithoutCoverExtractsCoverWithFFmpeg(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client, headers := loginUploadTest(t, site)
	coverBytes := testCoverJPEG(t)
	var gotExecutable string
	var gotArgs []string
	site.app.ffmpegLookPath = func(string) (string, error) {
		return "/fake/bin/ffmpeg", nil
	}
	site.app.ffmpegRun = func(ctx context.Context, executable string, args ...string) error {
		gotExecutable = executable
		gotArgs = append([]string(nil), args...)
		if len(args) == 0 {
			return errors.New("missing ffmpeg output path")
		}
		return os.WriteFile(args[len(args)-1], coverBytes, 0644)
	}

	body, contentType := uploadMultipart(t, map[string]string{
		"title":       "自动封面测试",
		"description": "没有手动选择封面",
		"category":    DefaultCategory,
	}, nil)
	resp, raw := site.request(client, http.MethodPost, "/api/uploads", body, contentType, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload init without cover: status %d body %s", resp.StatusCode, raw)
	}
	var initData struct {
		OK            bool   `json:"ok"`
		UploadID      string `json:"upload_id"`
		UUID          string `json:"uuid"`
		FCVID         string `json:"fcv_id"`
		CoverFilename string `json:"cover_filename"`
	}
	if err := json.Unmarshal([]byte(raw), &initData); err != nil || !initData.OK {
		t.Fatalf("decode upload init: %v body %s", err, raw)
	}
	if initData.CoverFilename != "" {
		t.Fatalf("cover should be generated after video stage, got filename %q", initData.CoverFilename)
	}
	if got := len(site.app.store.Videos()); got != 0 {
		t.Fatalf("cover-less init published %d videos", got)
	}

	videoBody, videoType := uploadMultipart(t, nil, []struct {
		name     string
		filename string
		data     []byte
	}{{"video", "clip.mp4", fakeUploadVideo()}})
	resp, raw = site.request(client, http.MethodPost, "/api/uploads/"+initData.UploadID+"/video", videoBody, videoType, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload video with auto cover: status %d body %s", resp.StatusCode, raw)
	}
	var result struct {
		OK    bool  `json:"ok"`
		Video Video `json:"video"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || !result.OK {
		t.Fatalf("decode upload result: %v body %s", err, raw)
	}
	if result.Video.CoverFilename != initData.UUID+"_cover.jpg" {
		t.Fatalf("unexpected generated cover filename: %q", result.Video.CoverFilename)
	}
	if result.Video.CoverSize != int64(len(coverBytes)) {
		t.Fatalf("generated cover size: got %d want %d", result.Video.CoverSize, len(coverBytes))
	}
	storedCover, err := os.ReadFile(filepath.Join(site.app.cfg.CoverDir, result.Video.CoverFilename))
	if err != nil || !bytes.Equal(storedCover, coverBytes) {
		t.Fatalf("generated cover was not published correctly: %v", err)
	}
	if _, err := os.Stat(filepath.Join(site.app.cfg.VideoDir, result.Video.VideoFilename)); err != nil {
		t.Fatalf("video missing after automatic cover publish: %v", err)
	}
	if videos := site.app.store.Videos(); len(videos) != 1 || videos[0].CoverFilename != result.Video.CoverFilename {
		t.Fatalf("unexpected published video record: %+v", videos)
	}
	if gotExecutable != "/fake/bin/ffmpeg" {
		t.Fatalf("ffmpeg executable: got %q", gotExecutable)
	}
	joined := strings.Join(gotArgs, " ")
	for _, want := range []string{"-i", "video.mp4", "-frames:v", "1", "cover.jpg"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ffmpeg arguments missing %q: %s", want, joined)
		}
	}
}

func TestUploadProvidedCoverSkipsFFmpeg(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client, headers := loginUploadTest(t, site)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	ran := false
	site.app.ffmpegLookPath = func(string) (string, error) {
		return "/fake/bin/ffmpeg", nil
	}
	site.app.ffmpegRun = func(context.Context, string, ...string) error {
		ran = true
		return nil
	}
	body, contentType := uploadMultipart(t, map[string]string{
		"title":    "手动封面优先",
		"category": DefaultCategory,
	}, []struct {
		name     string
		filename string
		data     []byte
	}{{"cover", "cover.png", png}})
	resp, raw := site.request(client, http.MethodPost, "/api/uploads", body, contentType, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload init with cover: status %d body %s", resp.StatusCode, raw)
	}
	var initData struct {
		UploadID      string `json:"upload_id"`
		UUID          string `json:"uuid"`
		CoverFilename string `json:"cover_filename"`
	}
	if err := json.Unmarshal([]byte(raw), &initData); err != nil {
		t.Fatalf("decode upload init: %v body %s", err, raw)
	}
	videoBody, videoType := uploadMultipart(t, nil, []struct {
		name     string
		filename string
		data     []byte
	}{{"video", "clip.mp4", fakeUploadVideo()}})
	resp, raw = site.request(client, http.MethodPost, "/api/uploads/"+initData.UploadID+"/video", videoBody, videoType, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload video with provided cover: status %d body %s", resp.StatusCode, raw)
	}
	if ran {
		t.Fatalf("ffmpeg must not run when the user provided a cover")
	}
	if initData.CoverFilename != initData.UUID+"_cover.png" {
		t.Fatalf("provided cover was not preserved: %q", initData.CoverFilename)
	}
}

func TestUploadAutoCoverFailureDoesNotPublish(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client, headers := loginUploadTest(t, site)
	site.app.ffmpegLookPath = func(string) (string, error) {
		return "/fake/bin/ffmpeg", nil
	}
	site.app.ffmpegRun = func(context.Context, string, ...string) error {
		return errors.New("invalid video")
	}
	body, contentType := uploadMultipart(t, map[string]string{
		"title":    "封面提取失败",
		"category": DefaultCategory,
	}, nil)
	resp, raw := site.request(client, http.MethodPost, "/api/uploads", body, contentType, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload init without cover: status %d body %s", resp.StatusCode, raw)
	}
	var initData struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal([]byte(raw), &initData); err != nil {
		t.Fatalf("decode upload init: %v body %s", err, raw)
	}
	videoBody, videoType := uploadMultipart(t, nil, []struct {
		name     string
		filename string
		data     []byte
	}{{"video", "clip.mp4", fakeUploadVideo()}})
	resp, raw = site.request(client, http.MethodPost, "/api/uploads/"+initData.UploadID+"/video", videoBody, videoType, headers)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("auto cover failure: status %d body %s", resp.StatusCode, raw)
	}
	if !strings.Contains(raw, "FFmpeg 自动生成视频封面失败") {
		t.Fatalf("auto cover failure message missing: %s", raw)
	}
	if got := len(site.app.store.Videos()); got != 0 {
		t.Fatalf("failed cover extraction published %d videos", got)
	}
	entries, err := os.ReadDir(site.app.cfg.CoverDir)
	if err != nil {
		t.Fatalf("read cover dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed cover extraction published cover files: %d", len(entries))
	}
}
