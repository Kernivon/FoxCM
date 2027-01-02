package foxcm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCloudreveConfigObjectURI(t *testing.T) {
	cfg := CloudreveConfig{Root: "Fox CM/子目录"}
	cfg.Normalize()
	if got, want := cfg.objectURI("videos", "a b.mp4"), "cloudreve://my/Fox%20CM/%E5%AD%90%E7%9B%AE%E5%BD%95/videos/a%20b.mp4"; got != want {
		t.Fatalf("objectURI = %q, want %q", got, want)
	}
	if got := cfg.resolveObjectURI("covers", "c.jpg", "cloudreve://my/old/covers/c.jpg"); got != "cloudreve://my/old/covers/c.jpg" {
		t.Fatalf("resolveObjectURI should keep the stored URI, got %q", got)
	}
	if got := cfg.resolveObjectURI("covers", "c.jpg", ""); got != cfg.objectURI("covers", "c.jpg") {
		t.Fatalf("resolveObjectURI fallback = %q", got)
	}

	valid := CloudreveConfig{BaseURL: "https://pan.example.com/", Email: "a@b.c", Password: "x"}
	valid.Normalize()
	if valid.BaseURL != "https://pan.example.com" || valid.Root != DefaultCloudreveRoot {
		t.Fatalf("normalize result = %+v", valid)
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, broken := range []CloudreveConfig{
		{BaseURL: "ftp://pan.example.com", Email: "a@b.c", Password: "x"},
		{BaseURL: "https://pan.example.com", Password: "x"},
		{BaseURL: "https://pan.example.com", Email: "a@b.c"},
		{BaseURL: "https://pan.example.com", Email: "a@b.c", Password: "x", Root: "../etc"},
		{BaseURL: "https://pan.example.com", Email: "a@b.c", Password: "x", ChunkSizeMB: 999},
	} {
		if err := broken.Validate(); err == nil {
			t.Fatalf("config %+v should be rejected", broken)
		}
	}
}

// fakeCloudreve implements the subset of the Cloudreve v4 API FoxCM uses, with
// an OneDrive storage policy (range PUTs + callback completion).
type fakeCloudreve struct {
	t      *testing.T
	server *httptest.Server

	mu          sync.Mutex
	logins      int
	folders     []string
	chunks      []string
	completed   bool
	deleted     []string
	uploaded    []byte
	contentType string
}

func newFakeCloudreve(t *testing.T) *fakeCloudreve {
	f := &fakeCloudreve{t: t}
	mux := http.NewServeMux()
	envelope := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}
	mux.HandleFunc("/api/v4/session/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.logins++
		f.mu.Unlock()
		envelope(w, map[string]any{"token": map[string]any{
			"access_token":    "access-1",
			"refresh_token":   "refresh-1",
			"access_expires":  time.Now().Add(time.Hour).Format(time.RFC3339),
			"refresh_expires": time.Now().Add(24 * time.Hour).Format(time.RFC3339),
		}})
	})
	mux.HandleFunc("/api/v4/file/create", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			URI string `json:"uri"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.folders = append(f.folders, payload.URI)
		f.mu.Unlock()
		envelope(w, map[string]any{"id": "folder"})
	})
	mux.HandleFunc("/api/v4/file/upload", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			var payload struct {
				URI      string `json:"uri"`
				Size     int64  `json:"size"`
				MimeType string `json:"mime_type"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			f.mu.Lock()
			f.contentType = payload.MimeType
			f.uploaded = make([]byte, 0, payload.Size)
			f.chunks = nil
			f.completed = false
			f.mu.Unlock()
			envelope(w, map[string]any{
				"session_id":      "session-1",
				"chunk_size":      1024 * 1024,
				"expires":         time.Now().Add(time.Hour).Unix(),
				"upload_urls":     []string{f.server.URL + "/ms/upload"},
				"callback_secret": "cbk",
				"storage_policy": map[string]any{
					"id": "policy-1", "name": "OneDrive", "type": "onedrive",
				},
			})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/ms/upload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.mu.Lock()
		f.chunks = append(f.chunks, r.Header.Get("Content-Range"))
		f.uploaded = append(f.uploaded, body...)
		f.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"nextExpectedRanges":[]}`))
	})
	mux.HandleFunc("/api/v4/callback/onedrive/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/session-1/cbk") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.completed = true
		f.mu.Unlock()
		envelope(w, nil)
	})
	mux.HandleFunc("/api/v4/file/url", func(w http.ResponseWriter, r *http.Request) {
		envelope(w, map[string]any{
			"urls":    []map[string]any{{"url": f.server.URL + "/dl/media"}},
			"expires": time.Now().Add(time.Hour).Format(time.RFC3339),
		})
	})
	mux.HandleFunc("/dl/media", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		data := append([]byte(nil), f.uploaded...)
		f.mu.Unlock()
		http.ServeContent(w, r, "media", time.Now(), bytes.NewReader(data))
	})
	mux.HandleFunc("/api/v4/file", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var payload struct {
			URIs []string `json:"uris"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.deleted = append(f.deleted, payload.URIs...)
		f.mu.Unlock()
		envelope(w, nil)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func TestCloudreveClientUploadPlaybackDelete(t *testing.T) {
	fake := newFakeCloudreve(t)
	client := newCloudreveClient(CloudreveConfig{
		BaseURL: fake.server.URL, Email: "store@example.com", Password: "secret",
		Root: "FoxCM", ChunkSizeMB: 1,
	})
	if err := client.EnsureFolders(t.Context()); err != nil {
		t.Fatalf("EnsureFolders: %v", err)
	}
	fake.mu.Lock()
	folders := append([]string(nil), fake.folders...)
	fake.mu.Unlock()
	if len(folders) != 2 || !strings.HasSuffix(folders[0], "/videos") || !strings.HasSuffix(folders[1], "/covers") {
		t.Fatalf("unexpected folders: %v", folders)
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "video.mp4")
	payload := bytes.Repeat([]byte("foxcm-cloudreve-"), 120000) // ~1.8 MiB
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	uri := client.cfg.objectURI("videos", "video.mp4")
	if err := client.UploadFile(t.Context(), uri, source, "video/mp4"); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}

	fake.mu.Lock()
	chunks := append([]string(nil), fake.chunks...)
	uploaded := append([]byte(nil), fake.uploaded...)
	completed := fake.completed
	logins := fake.logins
	contentType := fake.contentType
	fake.mu.Unlock()
	if logins != 1 {
		t.Fatalf("expected a single sign-in, got %d", logins)
	}
	if !completed {
		t.Fatalf("OneDrive completion callback was not sent")
	}
	if contentType != "video/mp4" {
		t.Fatalf("mime type forwarded to upload session = %q", contentType)
	}
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %v", chunks)
	}
	total := int64(len(payload))
	if !bytes.Equal(uploaded, payload) {
		t.Fatalf("uploaded bytes differ: got %d want %d", len(uploaded), len(payload))
	}
	for i, header := range chunks {
		if !strings.HasPrefix(header, "bytes ") || !strings.HasSuffix(header, "/"+strconv.FormatInt(total, 10)) {
			t.Fatalf("chunk %d has invalid Content-Range %q", i, header)
		}
	}

	target, err := client.DownloadURL(t.Context(), uri)
	if err != nil || !strings.HasSuffix(target, "/dl/media") {
		t.Fatalf("DownloadURL = %q, %v", target, err)
	}
	headers := http.Header{}
	headers.Set("Range", "bytes=2-5")
	resp, err := client.Open(t.Context(), http.MethodGet, uri, headers)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, payload[2:6]) {
		t.Fatalf("range read = %d %q", resp.StatusCode, string(body))
	}

	if err := client.Delete(t.Context(), uri); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	fake.mu.Lock()
	deleted := append([]string(nil), fake.deleted...)
	fake.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != uri {
		t.Fatalf("deleted = %v", deleted)
	}
}

func TestAdminSettingsShowsCdifitStorage(t *testing.T) {
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login status %d", resp.StatusCode)
	}
	resp, body := site.request(client, http.MethodGet, "/admin", nil, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin page status %d", resp.StatusCode)
	}
	for _, want := range []string{"Cdifit 统一存储", "cr_base_url", "cr-test-btn"} {
		if !strings.Contains(body, want) {
			t.Fatalf("admin settings page is missing %q", want)
		}
	}
	resp, body = site.adminAPI(client, http.MethodPut, "/api/admin/settings", map[string]any{
		"title": "FoxCM Test",
		"cloudreve": map[string]any{
			"enabled": false, "base_url": "", "email": "", "root": "", "chunk_size_mb": 0,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings: status %d body %s", resp.StatusCode, body)
	}
}

func TestCloudreveClientRejectsUnsupportedPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/session/token":
			_, _ = w.Write([]byte(`{"code":0,"data":{"token":{"access_token":"a","access_expires":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{"session_id":"s2","chunk_size":0,"storage_policy":{"id":"p","name":"S3","type":"s3"}}}`))
		}
	}))
	defer server.Close()
	client := newCloudreveClient(CloudreveConfig{BaseURL: server.URL, Email: "a@b.c", Password: "x"})
	dir := t.TempDir()
	source := filepath.Join(dir, "v.mp4")
	if err := os.WriteFile(source, []byte("data"), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := client.UploadFile(t.Context(), "cloudreve://my/FoxCM/videos/v.mp4", source, "video/mp4")
	if err == nil || !strings.Contains(err.Error(), "存储策略") {
		t.Fatalf("expected unsupported policy error, got %v", err)
	}
}
