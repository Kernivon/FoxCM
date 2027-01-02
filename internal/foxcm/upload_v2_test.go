package foxcm

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	testUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	testFCVPattern  = regexp.MustCompile(`^FCV-[0-9A-F]{12}$`)
)

func uploadMultipart(t *testing.T, fields map[string]string, files []struct {
	name     string
	filename string
	data     []byte
}) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := mw.WriteField(key, value); err != nil {
			t.Fatalf("write field %s: %v", key, err)
		}
	}
	for _, file := range files {
		part, err := mw.CreateFormFile(file.name, file.filename)
		if err != nil {
			t.Fatalf("create file %s: %v", file.name, err)
		}
		if _, err := part.Write(file.data); err != nil {
			t.Fatalf("write file %s: %v", file.name, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &body, mw.FormDataContentType()
}

func TestTwoStageUploadUsesUUIDAndFCVID(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status: %d", resp.StatusCode)
	}
	token := site.csrf(client, "/upload")
	apiHeaders := map[string]string{
		"X-CSRF-Token": token,
		"Accept":       "application/json",
	}

	_, uploadPage := site.request(client, http.MethodGet, "/upload", nil, "", nil)
	coverInput := strings.Index(uploadPage, `id="cover-file"`)
	videoInput := strings.Index(uploadPage, `id="video-file"`)
	if coverInput < 0 || videoInput < 0 || coverInput > videoInput {
		t.Fatalf("upload form must present the cover input before the video input")
	}
	if !strings.Contains(uploadPage, `id="upload-progress"`) || !strings.Contains(uploadPage, `data-upload-step="cover"`) {
		t.Fatalf("upload form is missing the staged progress UI")
	}
	if !strings.Contains(uploadPage, `data-max-size="`) {
		t.Fatalf("upload inputs are missing client-side size limits")
	}

	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	coverBody, contentType := uploadMultipart(t, map[string]string{
		"title":       "分阶段上传测试",
		"description": "验证 FCV ID、UUID 和 ArtPlayer",
		"category":    DefaultCategory,
	}, []struct {
		name     string
		filename string
		data     []byte
	}{{"cover", "cover.png", png}})
	resp, raw := site.request(client, http.MethodPost, "/api/uploads", coverBody, contentType, apiHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload init: status %d body %s", resp.StatusCode, raw)
	}
	var initData struct {
		OK            bool   `json:"ok"`
		UploadID      string `json:"upload_id"`
		FCVID         string `json:"fcv_id"`
		UUID          string `json:"uuid"`
		CoverFilename string `json:"cover_filename"`
	}
	if err := json.Unmarshal([]byte(raw), &initData); err != nil || !initData.OK {
		t.Fatalf("decode upload init: %v body %s", err, raw)
	}
	if !testUUIDPattern.MatchString(initData.UUID) || !testFCVPattern.MatchString(initData.FCVID) {
		t.Fatalf("invalid generated identifiers: uuid=%q fcv_id=%q", initData.UUID, initData.FCVID)
	}
	if initData.CoverFilename != initData.UUID+"_cover.png" {
		t.Fatalf("cover filename does not use the UUID: %q", initData.CoverFilename)
	}
	stagingDir := filepath.Join(site.app.cfg.UploadDir, initData.UploadID)
	if info, err := os.Stat(stagingDir); err != nil || !info.IsDir() {
		t.Fatalf("cover staging directory missing: %v", err)
	}
	if got := len(site.app.store.Videos()); got != 0 {
		t.Fatalf("cover stage must not publish a video record, got %d", got)
	}

	video := append([]byte{0, 0, 0, 0x18}, []byte("ftypisom\x00\x00\x02\x00isomiso2mp41")...)
	video = append(video, []byte("foxcm-staged-upload-payload")...)
	videoBody, contentType := uploadMultipart(t, nil, []struct {
		name     string
		filename string
		data     []byte
	}{{"video", "clip.mp4", video}})
	resp, raw = site.request(client, http.MethodPost, "/api/uploads/"+initData.UploadID+"/video", videoBody, contentType, apiHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload video: status %d body %s", resp.StatusCode, raw)
	}
	var result struct {
		OK      bool   `json:"ok"`
		FCVID   string `json:"fcv_id"`
		UUID    string `json:"uuid"`
		PlayURL string `json:"play_url"`
		Video   Video  `json:"video"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || !result.OK {
		t.Fatalf("decode upload result: %v body %s", err, raw)
	}
	if result.FCVID != initData.FCVID || result.UUID != initData.UUID || result.PlayURL != "/play/"+initData.FCVID {
		t.Fatalf("unexpected upload result: %+v", result)
	}
	if result.Video.VideoFilename != initData.UUID+".mp4" || result.Video.CoverFilename != initData.CoverFilename {
		t.Fatalf("stored media files are not UUID based: %+v", result.Video)
	}
	if result.Video.FCVID != initData.FCVID || result.Video.UUID != initData.UUID {
		t.Fatalf("stored video identifiers are missing: %+v", result.Video)
	}
	if _, err := os.Stat(stagingDir); !os.IsNotExist(err) {
		t.Fatalf("staging directory should be removed after publishing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(site.app.cfg.VideoDir, result.Video.VideoFilename)); err != nil {
		t.Fatalf("published video missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(site.app.cfg.CoverDir, result.Video.CoverFilename)); err != nil {
		t.Fatalf("published cover missing: %v", err)
	}
	if videos := site.app.store.Videos(); len(videos) != 1 || videos[0].FCVID != initData.FCVID {
		t.Fatalf("unexpected published records: %+v", videos)
	}

	for _, path := range []string{"/play/" + initData.FCVID, "/play/" + result.Video.VideoFilename} {
		resp, page := site.request(client, http.MethodGet, path, nil, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, resp.StatusCode)
		}
		for _, marker := range []string{
			`id="video-player"`,
			`data-video="` + initData.FCVID + `"`,
			`/static/vendor/artplayer/artplayer.js`,
			`/static/js/player.js`,
		} {
			if !strings.Contains(page, marker) {
				t.Fatalf("play page %s is missing %q", path, marker)
			}
		}
		if strings.Contains(page, "<video") {
			t.Fatalf("play page %s still renders a native video element instead of ArtPlayer", path)
		}
	}

	resp, page := site.request(client, http.MethodGet, "/", nil, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, `href="/play/`+initData.FCVID+`"`) {
		t.Fatalf("home page does not link to the video by FCV ID")
	}
	if strings.Contains(page, `href="/play/`+result.Video.VideoFilename+`"`) {
		t.Fatalf("home page leaks the internal UUID filename into video links")
	}

	resp, raw = site.request(client, http.MethodPost, "/api/videos/"+initData.FCVID+"/play", nil, "", apiHeaders)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, `"play_count":1`) {
		t.Fatalf("play tracking by FCV ID: status %d body %s", resp.StatusCode, raw)
	}
	commentBody := strings.NewReader(`{"comment_text":"通过 FCV ID 发表评论"}`)
	resp, raw = site.request(client, http.MethodPost, "/api/videos/"+initData.FCVID+"/comments", commentBody, "application/json", apiHeaders)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("comment by FCV ID: status %d body %s", resp.StatusCode, raw)
	}
	if comments := site.app.store.CommentsForVideo(result.Video.VideoFilename); len(comments) != 1 {
		t.Fatalf("comment was not attached to the canonical video file: %+v", comments)
	}

	// Cancelling an unfinished session removes the staged cover and publishes nothing.
	cancelBody, contentType := uploadMultipart(t, map[string]string{
		"title": "取消上传", "category": DefaultCategory,
	}, []struct {
		name     string
		filename string
		data     []byte
	}{{"cover", "cover.png", png}})
	resp, raw = site.request(client, http.MethodPost, "/api/uploads", cancelBody, contentType, apiHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel upload init: status %d body %s", resp.StatusCode, raw)
	}
	var cancelData struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal([]byte(raw), &cancelData); err != nil || cancelData.UploadID == "" {
		t.Fatalf("decode cancel upload: %v body %s", err, raw)
	}
	resp, raw = site.request(client, http.MethodDelete, "/api/uploads/"+cancelData.UploadID, nil, "", apiHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel upload: status %d body %s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(filepath.Join(site.app.cfg.UploadDir, cancelData.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("cancelled staging directory still exists")
	}
	if got := len(site.app.store.Videos()); got != 1 {
		t.Fatalf("cancelled upload changed the library: %d videos", got)
	}
}
