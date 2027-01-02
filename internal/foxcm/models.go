package foxcm

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const (
	DefaultCategory      = "其他"
	DefaultWebDAVRoot    = "FoxCM"
	DefaultCloudreveRoot = "FoxCM"
	MaxVideoSize         = int64(500 << 20) // 500 MiB
	MaxCoverSize         = int64(10 << 20)
	MaxAvatarSize        = int64(5 << 20)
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

type User struct {
	ID              string `json:"id"`
	Username        string `json:"username"`
	Email           string `json:"email,omitempty"`
	IsAdmin         bool   `json:"is_admin"`
	AvatarFile      string `json:"avatar_filename"`
	AvatarURL       string `json:"avatar_url,omitempty"`
	CreatedAt       string `json:"created_at"`
	LastLogin       string `json:"last_login"`
	Coins           int    `json:"coins"`
	LastCheckInDate string `json:"last_checkin_date,omitempty"`
	CheckInStreak   int    `json:"checkin_streak,omitempty"`
	PlayerPrefs     string `json:"player_prefs,omitempty"`

	legacyNumericID string
	legacyFormat    bool
}

func (u User) AvatarURLPath() string {
	return sanitizeAvatarURL(u.AvatarURL)
}

func (u *User) UnmarshalJSON(data []byte) error {
	type userAlias User
	aux := struct {
		*userAlias
		ID       json.RawMessage `json:"id"`
		CdifitID string          `json:"cdifit_id"`
	}{userAlias: (*userAlias)(u)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	id, legacyNumeric := storedUserID(aux.ID, aux.CdifitID)
	u.ID = id
	u.legacyNumericID = legacyNumeric
	u.legacyFormat = legacyNumeric != "" || strings.TrimSpace(aux.CdifitID) != ""
	return nil
}

func storedUserID(raw json.RawMessage, cdifitID string) (id, legacyNumeric string) {
	canonical := strings.TrimSpace(cdifitID)
	raw = bytes.TrimSpace(raw)
	var legacy string
	isNumber := false
	if len(raw) > 0 && raw[0] == '"' {
		_ = json.Unmarshal(raw, &legacy)
		legacy = strings.TrimSpace(legacy)
	} else if len(raw) > 0 && string(raw) != "null" {
		var number json.Number
		if json.Unmarshal(raw, &number) == nil {
			legacy = strings.TrimSpace(number.String())
			isNumber = true
		}
	}
	if isNumber && legacy != "" && legacy != "0" {
		legacyNumeric = "legacy-" + legacy
	}
	if canonical == "" {
		if isNumber {
			canonical = legacyNumeric
		} else {
			canonical = legacy
		}
	}
	return canonical, legacyNumeric
}

// sanitizeAvatarURL keeps only remote http(s) image addresses. Avatars are
// supplied by Cdifit and are never uploaded to FoxCM.
func sanitizeAvatarURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// cdifitAvatarURL builds Cdifit's documented avatar endpoint from the account
// identifier. The URL is used as the browser's image source; FoxCM never
// downloads or proxies the avatar. Userinfo responses may omit picture or
// return a URL on another host, so neither is relied upon.
func cdifitAvatarURL(baseURL, userID string) string {
	rawBase := strings.TrimSpace(baseURL)
	userID = strings.TrimSpace(userID)
	if rawBase == "" || userID == "" {
		return ""
	}
	u, err := url.Parse(rawBase)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	u.RawQuery = ""
	u.Fragment = ""
	base := strings.TrimRight(u.String(), "/")
	return sanitizeAvatarURL(base + "/api/v4/user/avatar/" + url.PathEscape(userID))
}

type Video struct {
	FCVID            string   `json:"fcv_id,omitempty"`
	UUID             string   `json:"uuid,omitempty"`
	VideoFilename    string   `json:"video_filename"`
	CoverFilename    string   `json:"cover_filename"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Uploader         string   `json:"uploader"`
	UploadTime       string   `json:"upload_time"`
	UserID           string   `json:"user_id"`
	PlayCount        int      `json:"play_count"`
	LikeCount        int      `json:"like_count"`
	FavoriteCount    int      `json:"favorite_count"`
	CommentCount     int      `json:"comment_count"`
	ViewsPerDay      int      `json:"views_per_day"`
	VideoStorageType string   `json:"video_storage_type"`
	VideoURL         string   `json:"video_url"`
	CoverStorageType string   `json:"cover_storage_type"`
	CoverURL         string   `json:"cover_url"`
	VideoSize        int64    `json:"video_size,omitempty"`
	CoverSize        int64    `json:"cover_size,omitempty"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
	Category         string   `json:"category"`
	LikedBy          []string `json:"liked_by,omitempty"`
	FavoritedBy      []string `json:"favorited_by,omitempty"`
	CoinCount        int      `json:"coin_count,omitempty"`
	TippedBy         []string `json:"tipped_by,omitempty"`
	DurationSec      float64  `json:"duration_sec,omitempty"`
	Width            int      `json:"width,omitempty"`
	Height           int      `json:"height,omitempty"`
}

func (v Video) IsLikedBy(userID string) bool {
	for _, id := range v.LikedBy {
		if id == userID {
			return true
		}
	}
	return false
}

func (v Video) IsFavoritedBy(userID string) bool {
	for _, id := range v.FavoritedBy {
		if id == userID {
			return true
		}
	}
	return false
}

func (v Video) IsTippedBy(userID string) bool {
	for _, id := range v.TippedBy {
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
func (v Video) PublicID() string {
	if v.FCVID != "" {
		return v.FCVID
	}
	return v.VideoFilename
}
func (v Video) PlayURL() string { return "/play/" + url.PathEscape(v.PublicID()) }

func (v Video) Copy() Video {
	out := v
	out.LikedBy = append([]string(nil), v.LikedBy...)
	out.FavoritedBy = append([]string(nil), v.FavoritedBy...)
	out.TippedBy = append([]string(nil), v.TippedBy...)
	return out
}

// UnmarshalJSON also accepts legacy numeric user references. Store.Load
// rewrites those references to the canonical cdifit_id.
func (v *Video) UnmarshalJSON(data []byte) error {
	type videoAlias Video
	aux := struct {
		*videoAlias
		UserID      json.RawMessage   `json:"user_id"`
		LikedBy     []json.RawMessage `json:"liked_by"`
		FavoritedBy []json.RawMessage `json:"favorited_by"`
		TippedBy    []json.RawMessage `json:"tipped_by"`
	}{videoAlias: (*videoAlias)(v)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	v.UserID = storedUserReference(aux.UserID)
	v.LikedBy = storedUserReferences(aux.LikedBy)
	v.FavoritedBy = storedUserReferences(aux.FavoritedBy)
	v.TippedBy = storedUserReferences(aux.TippedBy)
	return nil
}

type Comment struct {
	ID        int      `json:"id"`
	VideoID   string   `json:"video_filename"`
	UserID    string   `json:"user_id"`
	Username  string   `json:"username"`
	Text      string   `json:"comment_text"`
	CreatedAt string   `json:"comment_time"`
	Likes     int      `json:"likes"`
	LikedBy   []string `json:"liked_by"`
	AvatarURL string   `json:"-"`
	ParentID  int      `json:"parent_id,omitempty"`
	ReplyTo   string   `json:"reply_to_username,omitempty"`
}

func (c Comment) Copy() Comment {
	out := c
	out.LikedBy = append([]string(nil), c.LikedBy...)
	return out
}

func (c Comment) IsLikedBy(userID string) bool {
	for _, id := range c.LikedBy {
		if id == userID {
			return true
		}
	}
	return false
}

func (c *Comment) UnmarshalJSON(data []byte) error {
	type commentAlias Comment
	aux := struct {
		*commentAlias
		UserID  json.RawMessage   `json:"user_id"`
		LikedBy []json.RawMessage `json:"liked_by"`
	}{commentAlias: (*commentAlias)(c)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	c.UserID = storedUserReference(aux.UserID)
	c.LikedBy = storedUserReferences(aux.LikedBy)
	return nil
}

func storedUserReference(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var id string
		if json.Unmarshal(raw, &id) == nil {
			return strings.TrimSpace(id)
		}
		return ""
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		id := strings.TrimSpace(number.String())
		if id == "" || id == "0" {
			return ""
		}
		return "legacy-" + id
	}
	return ""
}

func storedUserReferences(raw []json.RawMessage) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if id := storedUserReference(item); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// WebDAVConfig is shared by videos and covers. Files are written to
// <url>/<root>/videos and <url>/<root>/covers.
type WebDAVConfig struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Username  string `json:"username"`
	Password  string `json:"password,omitempty"`
	Root      string `json:"root"`
	PublicURL string `json:"public_url,omitempty"`
}

// Normalize trims user input and applies safe defaults.
func (c *WebDAVConfig) Normalize() {
	c.URL = strings.TrimSpace(c.URL)
	c.Username = strings.TrimSpace(c.Username)
	c.Root = strings.Trim(strings.TrimSpace(c.Root), "/")
	c.PublicURL = strings.TrimRight(strings.TrimSpace(c.PublicURL), "/")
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
	if c.PublicURL != "" {
		if strings.ContainsAny(c.PublicURL, " \t\r\n\\") {
			return errInvalidWebDAVURL
		}
		p, err := url.Parse(c.PublicURL)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" || p.User != nil || p.RawQuery != "" || p.Fragment != "" {
			return errInvalidWebDAVURL
		}
	}
	return nil
}

// publicMediaOrigin returns the origin that must be allowed in CSP media-src
// when WebDAV objects are played through their direct download links.
func publicMediaOrigin(cfg WebDAVConfig) string {
	raw := strings.TrimSpace(cfg.PublicURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// CloudreveConfig points FoxCM at a Cloudreve v4 instance (Cdifit) that stores
// uploaded media through the official HTTP API. Credentials are used only on
// the server: access tokens live in memory and never reach the browser.
// Layout: <root>/videos/<file> and <root>/covers/<file>.
type CloudreveConfig struct {
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"base_url"`
	Email       string `json:"email"`
	Password    string `json:"password,omitempty"`
	Root        string `json:"root"`
	ChunkSizeMB int    `json:"chunk_size_mb,omitempty"`
}

// Normalize trims user input and applies safe defaults.
func (c *CloudreveConfig) Normalize() {
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	c.Email = strings.TrimSpace(c.Email)
	c.Root = strings.Trim(strings.TrimSpace(c.Root), "/")
	if c.Root == "" {
		c.Root = DefaultCloudreveRoot
	}
}

// Validate checks configuration used by storage operations.
func (c CloudreveConfig) Validate() error {
	c.Normalize()
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errInvalidCloudreveConfig
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errInvalidCloudreveConfig
	}
	if c.Email == "" || c.Password == "" {
		return errInvalidCloudreveConfig
	}
	if c.ChunkSizeMB < 0 || c.ChunkSizeMB > 64 {
		return errInvalidCloudreveConfig
	}
	if strings.ContainsAny(c.Root, "\\") {
		return errInvalidCloudreveConfig
	}
	for _, segment := range strings.Split(c.Root, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return errInvalidCloudreveConfig
		}
	}
	return nil
}

func (c CloudreveConfig) collectionURI(kind string) string {
	root := strings.Trim(strings.TrimSpace(c.Root), "/")
	if root == "" {
		root = DefaultCloudreveRoot
	}
	return "cloudreve://my/" + escapeSegments(root) + "/" + kind
}

// objectURI builds the Cloudreve file URI of a stored media object. The URI is
// the durable identity of the object, so it is recorded in the video record.
func (c CloudreveConfig) objectURI(kind, filename string) string {
	return c.collectionURI(kind) + "/" + url.PathEscape(filename)
}

// resolveObjectURI prefers the URI recorded with the object, so a later root
// change does not orphan files uploaded earlier.
func (c CloudreveConfig) resolveObjectURI(kind, filename, stored string) string {
	if isCloudreveURI(stored) {
		return strings.TrimSpace(stored)
	}
	return c.objectURI(kind, filename)
}

func isCloudreveURI(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "cloudreve://")
}

var errInvalidCloudreveConfig = errors.New("Cdifit 存储地址、账号或根目录无效")

type SystemConfig struct {
	Title      string           `json:"title"`
	WebDAV     WebDAVConfig     `json:"webdav"`
	Cloudreve  CloudreveConfig  `json:"cloudreve"`
	Coins      CoinConfig       `json:"coins"`
	Moderation ModerationConfig `json:"moderation"`
}

// ModerationConfig controls sensitive-word filtering and the upload media
// limits checked by ffprobe. Limits are inclusive maximums.
type ModerationConfig struct {
	SensitiveWords []string `json:"sensitive_words"`
	MaxDurationSec int      `json:"max_duration_sec"`
	MaxWidth       int      `json:"max_width"`
	MaxHeight      int      `json:"max_height"`
}

func DefaultModerationConfig() ModerationConfig {
	return ModerationConfig{
		SensitiveWords: []string{"傻逼", "操你妈", "色情", "赌博", "毒品", "刷单", "代刷", "加微信", "免费领取", "点击链接"},
		MaxDurationSec: 14400,
		MaxWidth:       7680,
		MaxHeight:      4320,
	}
}

func (c *ModerationConfig) Normalize() {
	cleaned := make([]string, 0, len(c.SensitiveWords))
	seen := map[string]bool{}
	for _, word := range c.SensitiveWords {
		word = strings.TrimSpace(word)
		if word == "" || seen[strings.ToLower(word)] {
			continue
		}
		seen[strings.ToLower(word)] = true
		cleaned = append(cleaned, word)
	}
	c.SensitiveWords = cleaned
	if c.MaxDurationSec == 0 && c.MaxWidth == 0 && c.MaxHeight == 0 {
		d := DefaultModerationConfig()
		c.MaxDurationSec, c.MaxWidth, c.MaxHeight = d.MaxDurationSec, d.MaxWidth, d.MaxHeight
	}
}

func (c ModerationConfig) Valid() bool {
	return c.MaxDurationSec > 0 && c.MaxDurationSec <= 86400 &&
		c.MaxWidth > 0 && c.MaxWidth <= 15360 &&
		c.MaxHeight > 0 && c.MaxHeight <= 8640 &&
		len(c.SensitiveWords) <= 2000
}

// Report is a user-submitted moderation report for a video, comment or danmaku.
type Report struct {
	ID           int64  `json:"id"`
	TargetType   string `json:"target_type"`
	VideoID      string `json:"video_id"`
	TargetID     string `json:"target_id,omitempty"`
	Reason       string `json:"reason"`
	Detail       string `json:"detail,omitempty"`
	ReporterID   string `json:"reporter_id"`
	ReporterName string `json:"reporter_name"`
	Status       string `json:"status"`
	HandlerID    string `json:"handler_id,omitempty"`
	HandlerName  string `json:"handler_name,omitempty"`
	CreatedAt    string `json:"created_at"`
	HandledAt    string `json:"handled_at,omitempty"`
}

// Notification is delivered to a user's message center.
type Notification struct {
	ID           int64  `json:"id"`
	UserID       string `json:"user_id"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Link         string `json:"link"`
	FromUserID   string `json:"from_user_id,omitempty"`
	FromUsername string `json:"from_username,omitempty"`
	Read         bool   `json:"read"`
	CreatedAt    string `json:"created_at"`
}

// WatchHistory stores the latest playback position for a user and video.
type WatchHistory struct {
	UserID    string  `json:"user_id"`
	VideoID   string  `json:"video_id"`
	Position  float64 `json:"position_sec"`
	Duration  float64 `json:"duration_sec"`
	UpdatedAt string  `json:"updated_at"`
	Video     *Video  `json:"video,omitempty"`
}

// Playlist is a user-curated collection of videos.
type Playlist struct {
	ID          int64  `json:"id"`
	UserID      string `json:"user_id"`
	Username    string `json:"username,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IsPublic    bool   `json:"is_public"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	VideoCount  int    `json:"video_count,omitempty"`
	CoverURL    string `json:"cover_url,omitempty"`
}

type PlaylistVideo struct {
	PlaylistID int64  `json:"playlist_id"`
	VideoID    string `json:"video_id"`
	Position   int    `json:"position"`
	AddedAt    string `json:"added_at"`
}

// CoinConfig controls the daily check-in reward range and the price of one tip.
// Min and Max are inclusive.
type CoinConfig struct {
	CheckinMin int `json:"checkin_min"`
	CheckinMax int `json:"checkin_max"`
	TipCost    int `json:"tip_cost"`
}

func DefaultCoinConfig() CoinConfig {
	return CoinConfig{CheckinMin: 1, CheckinMax: 5, TipCost: 1}
}

func (c CoinConfig) Valid() bool {
	return c.CheckinMin >= 1 && c.CheckinMax >= c.CheckinMin && c.CheckinMax <= 10000 && c.TipCost >= 1 && c.TipCost <= 1000
}

// Normalize replaces an absent/legacy coin config with safe defaults. Partial
// administrator configuration is preserved so invalid values reach validation
// instead of being silently rewritten.
func (c *CoinConfig) Normalize() {
	if c.CheckinMin == 0 && c.CheckinMax == 0 && c.TipCost == 0 {
		*c = DefaultCoinConfig()
	}
}

// CoinTransaction is an immutable ledger entry. Amount is positive for
// incoming coins and negative for outgoing coins; Balance is the user's balance
// immediately after this entry.
type CoinTransaction struct {
	ID        int    `json:"id"`
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	Kind      string `json:"kind"`
	Amount    int    `json:"amount"`
	Balance   int    `json:"balance"`
	Note      string `json:"note,omitempty"`
	RelatedID string `json:"related_id,omitempty"`
	CreatedAt string `json:"created_at"`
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
	Coins       CoinConfig   `json:"coins"`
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

// Danmaku is a viewer-submitted scrolling comment attached to a moment in a
// video. VideoID is the immutable media filename, so renaming a display title
// never detaches its timeline comments.
type Danmaku struct {
	ID        int64   `json:"id"`
	VideoID   string  `json:"video_id"`
	UserID    string  `json:"user_id"`
	Username  string  `json:"username"`
	Content   string  `json:"content"`
	Color     string  `json:"color"`
	Mode      string  `json:"mode"`
	TimeSec   float64 `json:"time_sec"`
	CreatedAt string  `json:"created_at"`
}

type Stats struct {
	TotalUsers          int   `json:"total_users"`
	TotalVideos         int   `json:"total_videos"`
	TotalComments       int   `json:"total_comments"`
	TotalDanmaku        int   `json:"total_danmaku"`
	TodayUploads        int   `json:"today_uploads"`
	TotalPlays          int   `json:"total_plays"`
	TotalLikes          int   `json:"total_likes"`
	TotalFavorites      int   `json:"total_favorites"`
	TotalStorage        int64 `json:"total_storage"`
	CoinsInCirculation  int   `json:"coins_in_circulation"`
	TodayCheckins       int   `json:"today_checkins"`
	TodayCheckinRewards int   `json:"today_checkin_rewards"`
	TodayTips           int   `json:"today_tips"`
}
