package main

import (
	"net/url"
	"strings"
)

const (
	DefaultCategory   = "其他"
	DefaultWebDAVRoot = "FoxCM"
	MaxVideoSize      = int64(500 << 20) // 500 MiB
	MaxCoverSize      = int64(10 << 20)
	MaxAvatarSize     = int64(5 << 20)
)

var allowedCategories = []string{"生活", "科技", "娱乐", "教育", "音乐", "其他"}

var allowedVideoExt = map[string]string{
	"mp4":  "video/mp4",
	"webm": "video/webm",
	"mov":  "video/quicktime",
	"avi":  "video/x-msvideo",
	"mkv":  "video/x-matroska",
}

var allowedImageExt = map[string]string{
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"png":  "image/png",
	"gif":  "image/gif",
	"webp": "image/webp",
}

// User is a local profile linked to a Cdifit account. Passwords are never
// stored locally; authentication always happens against Cdifit.
type User struct {
	ID         int    `json:"id"`
	Username   string `json:"username"`
	Email      string `json:"email,omitempty"`
	CdifitID   string `json:"cdifit_id,omitempty"`
	IsAdmin    bool   `json:"is_admin"`
	AvatarFile string `json:"avatar_filename"`
	CreatedAt  string `json:"created_at"`
	LastLogin  string `json:"last_login"`
}

func (u User) AvatarURLPath() string {
	if u.AvatarFile == "" {
		return ""
	}
	return "/media/avatars/" + url.PathEscape(u.AvatarFile)
}

type Video struct {
	VideoFilename    string `json:"video_filename"`
	CoverFilename    string `json:"cover_filename"`
	Title            string `json:"title"`
	Description      string `json:"description"`
	Uploader         string `json:"uploader"`
	UploadTime       string `json:"upload_time"`
	UserID           int    `json:"user_id"`
	PlayCount        int    `json:"play_count"`
	LikeCount        int    `json:"like_count"`
	CommentCount     int    `json:"comment_count"`
	ViewsPerDay      int    `json:"views_per_day"`
	VideoStorageType string `json:"video_storage_type"`
	VideoURL         string `json:"video_url"`
	CoverStorageType string `json:"cover_storage_type"`
	CoverURL         string `json:"cover_url"`
	VideoSize        int64  `json:"video_size,omitempty"`
	CoverSize        int64  `json:"cover_size,omitempty"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
	Category         string `json:"category"`
	LikedBy          []int  `json:"liked_by,omitempty"`
}

func (v Video) IsLikedBy(userID int) bool {
	for _, id := range v.LikedBy {
		if id == userID {
			return true
		}
	}
	return false
}

func (v Video) MediaURL() string { return "/media/videos/" + url.PathEscape(v.VideoFilename) }
func (v Video) CoverURLPath() string {
	return "/media/covers/" + url.PathEscape(v.CoverFilename)
}
func (v Video) PlayURL() string { return "/play/" + url.PathEscape(v.VideoFilename) }

func (v Video) Copy() Video {
	out := v
	out.LikedBy = append([]int(nil), v.LikedBy...)
	return out
}

type Comment struct {
	ID        int    `json:"id"`
	VideoID   string `json:"video_filename"`
	UserID    int    `json:"user_id"`
	Username  string `json:"username"`
	Text      string `json:"comment_text"`
	CreatedAt string `json:"comment_time"`
	Likes     int    `json:"likes"`
	LikedBy   []int  `json:"liked_by"`
}

func (c Comment) Copy() Comment {
	out := c
	out.LikedBy = append([]int(nil), c.LikedBy...)
	return out
}

func (c Comment) IsLikedBy(userID int) bool {
	for _, id := range c.LikedBy {
		if id == userID {
			return true
		}
	}
	return false
}

// WebDAVConfig is shared by videos and covers. Files are written to
// <url>/<root>/videos and <url>/<root>/covers.
type WebDAVConfig struct {
	Enabled  bool   `json:"enabled"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Root     string `json:"root"`
}

// Normalize trims user input and applies safe defaults.
func (c *WebDAVConfig) Normalize() {
	c.URL = strings.TrimSpace(c.URL)
	c.Username = strings.TrimSpace(c.Username)
	c.Root = strings.Trim(strings.TrimSpace(c.Root), "/")
	if c.Root == "" {
		c.Root = DefaultWebDAVRoot
	}
}

// Validate checks configuration that would be used for storage operations.
func (c WebDAVConfig) Validate() error {
	c.Normalize()
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errInvalidWebDAVURL
	}
	if u.User != nil {
		return errInvalidWebDAVURL
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errInvalidWebDAVURL
	}
	if strings.ContainsAny(c.Root, "\\") {
		return errInvalidWebDAVURL
	}
	for _, segment := range strings.Split(c.Root, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return errInvalidWebDAVURL
		}
	}
	return nil
}

type SystemConfig struct {
	Title  string       `json:"title"`
	WebDAV WebDAVConfig `json:"webdav"`
}

// legacyWebDAV matches the old split video/cover configuration files.
type legacyWebDAV struct {
	Enabled  bool   `json:"enabled"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type systemConfigFile struct {
	Title       string       `json:"title"`
	WebDAV      WebDAVConfig `json:"webdav"`
	WebDAVVideo legacyWebDAV `json:"webdav_video"`
	WebDAVCover legacyWebDAV `json:"webdav_cover"`
}

type CategoryStat struct {
	Name  string
	Count int
}

type AdminUserRow struct {
	User
	VideoCount int `json:"video_count"`
}

type AdminCommentRow struct {
	Comment    Comment `json:"comment"`
	VideoTitle string  `json:"video_title"`
	VideoID    string  `json:"video_id"`
}

type AdminVideoRow struct {
	Video
	CommentTotal int `json:"comment_total"`
}

type Stats struct {
	TotalUsers    int   `json:"total_users"`
	TotalVideos   int   `json:"total_videos"`
	TotalComments int   `json:"total_comments"`
	TodayUploads  int   `json:"today_uploads"`
	TotalPlays    int   `json:"total_plays"`
	TotalLikes    int   `json:"total_likes"`
	TotalStorage  int64 `json:"total_storage"`
}
