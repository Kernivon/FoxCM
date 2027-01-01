package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	errNotFound         = errors.New("资源不存在")
	errInvalidWebDAVURL = errors.New("WebDAV 地址或根目录无效，请填写以 http(s):// 开头的完整地址")
	errLastAdmin        = errors.New("至少需要保留一名管理员")
	errSelfDelete       = errors.New("不能删除当前登录的账号")
	errHasContent       = errors.New("该用户仍有视频，请勾选“同时删除其视频”后再删除")
	errInvalidCategory  = errors.New("不支持的视频分类")
)

const timeLayout = "2006-01-02 15:04:05"

func nowString() string { return time.Now().Format(timeLayout) }

func parseTime(value string) time.Time {
	if t, err := time.ParseInLocation(timeLayout, value, time.Local); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t
	}
	return time.Time{}
}

// Store owns all mutable application data. Every exported method is safe for
// concurrent use and returns copies so handlers never mutate shared state.
type Store struct {
	mu       sync.RWMutex
	dataDir  string
	users    []User
	videos   []Video
	comments map[string][]Comment
	config   SystemConfig
}

func NewStore(dataDir string) *Store {
	s := &Store{
		dataDir:  dataDir,
		comments: map[string][]Comment{},
		config:   SystemConfig{Title: "FoxCM"},
	}
	s.config.WebDAV.Root = DefaultWebDAVRoot
	return s
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.loadUsersLocked(); err != nil {
		return err
	}
	if err := s.loadVideosLocked(); err != nil {
		return err
	}
	if err := s.loadCommentsLocked(); err != nil {
		return err
	}
	if err := s.loadConfigLocked(); err != nil {
		return err
	}
	return nil
}

func readJSONFile(path string, target any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(data, target); err != nil {
		return false, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	return true, nil
}

func (s *Store) loadUsersLocked() error {
	path := filepath.Join(s.dataDir, "users.json")
	found, err := readJSONFile(path, &s.users)
	if err != nil {
		return err
	}
	if !found {
		// Earlier versions stored the account list in user.json.
		if _, err := readJSONFile(filepath.Join(s.dataDir, "user.json"), &s.users); err != nil {
			return err
		}
	}
	for i := range s.users {
		s.users[i].Username = strings.TrimSpace(s.users[i].Username)
		s.users[i].Email = strings.ToLower(strings.TrimSpace(s.users[i].Email))
	}
	return nil
}

func (s *Store) loadVideosLocked() error {
	if _, err := readJSONFile(filepath.Join(s.dataDir, "videos.json"), &s.videos); err != nil {
		return err
	}
	for i := range s.videos {
		v := &s.videos[i]
		if v.Category == "" {
			v.Category = DefaultCategory
		}
		if v.VideoStorageType == "" {
			v.VideoStorageType = "local"
		}
		if v.CoverStorageType == "" {
			v.CoverStorageType = v.VideoStorageType
		}
		if v.CreatedAt == "" {
			v.CreatedAt = v.UploadTime
		}
		if v.UploadTime == "" {
			v.UploadTime = v.CreatedAt
		}
	}
	return nil
}

func (s *Store) loadCommentsLocked() error {
	s.comments = map[string][]Comment{}
	if _, err := readJSONFile(filepath.Join(s.dataDir, "comments.json"), &s.comments); err != nil {
		return err
	}
	if s.comments == nil {
		s.comments = map[string][]Comment{}
	}
	return nil
}

func (s *Store) loadConfigLocked() error {
	path := filepath.Join(s.dataDir, "system.json")
	var file systemConfigFile
	found, err := readJSONFile(path, &file)
	if err != nil {
		return err
	}
	if !found {
		s.config = SystemConfig{Title: "FoxCM", WebDAV: WebDAVConfig{Root: DefaultWebDAVRoot}}
		return nil
	}
	title := strings.TrimSpace(file.Title)
	if title == "" {
		title = "FoxCM"
	}
	dav := file.WebDAV
	// Migrate the old split video/cover settings into one shared config.
	if dav.URL == "" {
		legacy := file.WebDAVVideo
		if legacy.URL == "" {
			legacy = file.WebDAVCover
		}
		if legacy.URL != "" {
			dav = WebDAVConfig{Enabled: legacy.Enabled, URL: legacy.URL, Username: legacy.Username, Password: legacy.Password}
		}
	}
	dav.Normalize()
	if dav.Enabled && dav.Validate() != nil {
		log.Printf("警告: 现有 WebDAV 配置无效，已暂时禁用；请在后台重新配置后再启用")
		dav.Enabled = false
	}
	s.config = SystemConfig{Title: title, WebDAV: dav}
	return nil
}

func writeJSONAtomic(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".foxcm-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		// Chmod is not supported on every platform; the file still gets the
		// default mode there.
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (s *Store) saveUsersLocked() error {
	return writeJSONAtomic(filepath.Join(s.dataDir, "users.json"), s.users)
}

func (s *Store) saveVideosLocked() error {
	if s.videos == nil {
		s.videos = []Video{}
	}
	return writeJSONAtomic(filepath.Join(s.dataDir, "videos.json"), s.videos)
}

func (s *Store) saveCommentsLocked() error {
	return writeJSONAtomic(filepath.Join(s.dataDir, "comments.json"), s.comments)
}

func (s *Store) saveConfigLocked() error {
	return writeJSONAtomic(filepath.Join(s.dataDir, "system.json"), s.config)
}

// ---- Users ----

func (s *Store) Users() []User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]User(nil), s.users...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) UserByID(id int) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.users {
		if u.ID == id {
			return u, true
		}
	}
	return User{}, false
}

func (s *Store) UserByUsername(username string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.users {
		if strings.EqualFold(u.Username, username) {
			return u, true
		}
	}
	return User{}, false
}

func sanitizeUsername(raw, email string) string {
	name := strings.TrimSpace(raw)
	if name == "" && email != "" {
		if at := strings.IndexByte(email, '@'); at > 0 {
			name = email[:at]
		}
	}
	if name == "" {
		name = "用户"
	}
	runes := []rune(name)
	if len(runes) > 24 {
		runes = runes[:24]
	}
	return string(runes)
}

func (s *Store) uniqueUsernameLocked(desired string, skipID int) string {
	base := desired
	if base == "" {
		base = "用户"
	}
	candidate := base
	for i := 2; ; i++ {
		taken := false
		for _, u := range s.users {
			if u.ID != skipID && strings.EqualFold(u.Username, candidate) {
				taken = true
				break
			}
		}
		if !taken {
			return candidate
		}
		candidate = fmt.Sprintf("%s%d", base, i)
	}
}

// UpsertCdifitUser creates or refreshes the local profile after a successful
// Cdifit login. Accounts present in FOXCM_ADMIN_EMAILS are promoted; when no
// allow-list is configured, the very first account becomes the administrator.
func (s *Store) UpsertCdifitUser(info CdifitUser, adminEmails map[string]bool) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	email := strings.ToLower(strings.TrimSpace(info.Email))
	idx := -1
	for i := range s.users {
		u := &s.users[i]
		if info.ID != "" && u.CdifitID == info.ID {
			idx = i
			break
		}
		if email != "" && strings.EqualFold(u.Email, email) {
			idx = i
			break
		}
	}
	now := nowString()
	var user User
	if idx < 0 {
		maxID := 0
		for _, u := range s.users {
			if u.ID > maxID {
				maxID = u.ID
			}
		}
		user = User{
			ID:        maxID + 1,
			Email:     email,
			CdifitID:  info.ID,
			IsAdmin:   (len(s.users) == 0 && len(adminEmails) == 0) || adminEmails[email],
			CreatedAt: now,
			LastLogin: now,
		}
		user.Username = s.uniqueUsernameLocked(sanitizeUsername(info.Username, email), 0)
		s.users = append(s.users, user)
	} else {
		user = s.users[idx]
		if email != "" {
			user.Email = email
		}
		if info.ID != "" {
			user.CdifitID = info.ID
		}
		desired := sanitizeUsername(info.Username, user.Email)
		if desired != "" && !strings.EqualFold(desired, user.Username) {
			user.Username = s.uniqueUsernameLocked(desired, user.ID)
		}
		if adminEmails[strings.ToLower(user.Email)] {
			user.IsAdmin = true
		}
		user.LastLogin = now
		s.users[idx] = user
	}
	if err := s.saveUsersLocked(); err != nil {
		return user, err
	}
	return user, nil
}

func (s *Store) adminCountLocked() int {
	n := 0
	for _, u := range s.users {
		if u.IsAdmin {
			n++
		}
	}
	return n
}

func (s *Store) SetAdmin(id int, isAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.users {
		if s.users[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errNotFound
	}
	if !isAdmin && s.users[idx].IsAdmin && s.adminCountLocked() <= 1 {
		return errLastAdmin
	}
	s.users[idx].IsAdmin = isAdmin
	return s.saveUsersLocked()
}

type DeleteUserResult struct {
	DeletedVideos []Video
	AvatarFile    string
}

func removeInt(list []int, target int) ([]int, bool) {
	out := make([]int, 0, len(list))
	found := false
	for _, v := range list {
		if v == target {
			found = true
			continue
		}
		out = append(out, v)
	}
	return out, found
}

// DeleteUser removes the profile. With deleteContent, owned videos and their
// comments are deleted too; otherwise the operation fails while videos exist.
// The user's comments and likes on other videos are always cleaned up.
func (s *Store) DeleteUser(id int, deleteContent bool, actorID int) (DeleteUserResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == actorID {
		return DeleteUserResult{}, errSelfDelete
	}
	idx := -1
	for i := range s.users {
		if s.users[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return DeleteUserResult{}, errNotFound
	}
	user := s.users[idx]
	owned := 0
	for _, v := range s.videos {
		if v.UserID == id {
			owned++
		}
	}
	if owned > 0 && !deleteContent {
		return DeleteUserResult{}, errHasContent
	}
	if user.IsAdmin && s.adminCountLocked() <= 1 {
		return DeleteUserResult{}, errLastAdmin
	}

	result := DeleteUserResult{AvatarFile: user.AvatarFile}
	keptVideos := make([]Video, 0, len(s.videos))
	for _, v := range s.videos {
		if v.UserID == id {
			result.DeletedVideos = append(result.DeletedVideos, v)
			delete(s.comments, v.VideoFilename)
			continue
		}
		keptVideos = append(keptVideos, v)
	}
	s.videos = keptVideos

	for filename, list := range s.comments {
		filtered := make([]Comment, 0, len(list))
		for _, c := range list {
			if c.UserID == id {
				continue
			}
			if _, removed := removeInt(c.LikedBy, id); removed && c.Likes > 0 {
				c.Likes--
			}
			filtered = append(filtered, c)
		}
		if len(filtered) == 0 {
			delete(s.comments, filename)
		} else {
			s.comments[filename] = filtered
		}
	}
	for i := range s.videos {
		v := &s.videos[i]
		if _, removed := removeInt(v.LikedBy, id); removed && v.LikeCount > 0 {
			v.LikeCount--
		}
		v.CommentCount = len(s.comments[v.VideoFilename])
	}

	s.users = append(s.users[:idx], s.users[idx+1:]...)
	if err := s.saveUsersLocked(); err != nil {
		return result, err
	}
	if err := s.saveVideosLocked(); err != nil {
		return result, err
	}
	if err := s.saveCommentsLocked(); err != nil {
		return result, err
	}
	return result, nil
}

func (s *Store) UpdateAvatar(userID int, filename string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == userID {
			old := s.users[i].AvatarFile
			s.users[i].AvatarFile = filename
			return old, s.saveUsersLocked()
		}
	}
	return "", errNotFound
}

func (s *Store) AdminUsers(query string, page, pageSize int) ([]AdminUserRow, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	rows := make([]AdminUserRow, 0, len(s.users))
	counts := map[int]int{}
	for _, v := range s.videos {
		counts[v.UserID]++
	}
	for _, u := range s.users {
		if q != "" {
			hay := strings.ToLower(fmt.Sprintf("%s %s %s", u.Username, u.Email, u.CdifitID))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		rows = append(rows, AdminUserRow{User: u, VideoCount: counts[u.ID]})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	page, pageSize = normalizePage(page, pageSize)
	total := len(rows)
	start, end := pageBounds(total, page, pageSize)
	return rows[start:end], total
}

// ---- Videos ----

func (s *Store) GetVideo(filename string) (Video, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.videos {
		if v.VideoFilename == filename {
			return v.Copy(), true
		}
	}
	return Video{}, false
}

func (s *Store) Videos() []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Video, len(s.videos))
	for i, v := range s.videos {
		out[i] = v.Copy()
	}
	return out
}

func hotScore(v Video, now time.Time) float64 {
	created := parseTime(v.CreatedAt)
	ageHours := now.Sub(created).Hours()
	if ageHours < 1 {
		ageHours = 1
	}
	base := float64(v.PlayCount) + float64(v.LikeCount)*2 + float64(v.CommentCount)*3
	return base / (1.0 + ageHours/24.0)
}

// ListVideosSorted returns copies in the requested order: hot, newest, likes, views.
func (s *Store) ListVideosSorted(sortBy string) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Video, len(s.videos))
	for i, v := range s.videos {
		out[i] = v.Copy()
	}
	now := time.Now()
	switch sortBy {
	case "newest":
		sort.SliceStable(out, func(i, j int) bool {
			return parseTime(out[i].CreatedAt).After(parseTime(out[j].CreatedAt))
		})
	case "likes":
		sort.SliceStable(out, func(i, j int) bool { return out[i].LikeCount > out[j].LikeCount })
	case "views":
		sort.SliceStable(out, func(i, j int) bool { return out[i].PlayCount > out[j].PlayCount })
	case "hot":
		fallthrough
	default:
		sortBy = "hot"
		sort.SliceStable(out, func(i, j int) bool {
			return hotScore(out[i], now) > hotScore(out[j], now)
		})
	}
	return out
}

func normalizeSort(value string) string {
	switch value {
	case "newest", "likes", "views", "hot":
		return value
	default:
		return "hot"
	}
}

func (s *Store) UserVideos(userID int) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Video{}
	for _, v := range s.videos {
		if v.UserID == userID {
			out = append(out, v.Copy())
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return parseTime(out[i].CreatedAt).After(parseTime(out[j].CreatedAt))
	})
	return out
}

func (s *Store) AddVideo(v Video) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.videos {
		if existing.VideoFilename == v.VideoFilename {
			return errors.New("视频文件名已存在")
		}
	}
	s.videos = append(s.videos, v.Copy())
	return s.saveVideosLocked()
}

func (s *Store) UpdateVideo(filename, title, description, category string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !isAllowedCategory(category) {
		return Video{}, errInvalidCategory
	}
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			s.videos[i].Title = title
			s.videos[i].Description = description
			s.videos[i].Category = category
			s.videos[i].UpdatedAt = nowString()
			if err := s.saveVideosLocked(); err != nil {
				return Video{}, err
			}
			return s.videos[i].Copy(), nil
		}
	}
	return Video{}, errNotFound
}

// DeleteVideo removes a record and its comments, returning the deleted video
// so the caller can clean up media files.
func (s *Store) DeleteVideo(filename string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			v := s.videos[i].Copy()
			s.videos = append(s.videos[:i], s.videos[i+1:]...)
			delete(s.comments, filename)
			if err := s.saveVideosLocked(); err != nil {
				return v, err
			}
			if err := s.saveCommentsLocked(); err != nil {
				return v, err
			}
			return v, nil
		}
	}
	return Video{}, errNotFound
}

func (s *Store) RecordPlay(filename string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			v := &s.videos[i]
			v.PlayCount++
			days := time.Since(parseTime(v.CreatedAt)).Hours() / 24
			if days < 1 {
				days = 1
			}
			v.ViewsPerDay = int(float64(v.PlayCount) / days)
			v.UpdatedAt = nowString()
			if err := s.saveVideosLocked(); err != nil {
				return Video{}, err
			}
			return v.Copy(), nil
		}
	}
	return Video{}, errNotFound
}

// ToggleVideoLike adds or removes a like for the user and keeps LikeCount in
// sync, preventing repeated likes of the same video.
func (s *Store) ToggleVideoLike(filename string, userID int) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.videos {
		if s.videos[i].VideoFilename != filename {
			continue
		}
		v := &s.videos[i]
		if existing, liked := removeInt(v.LikedBy, userID); liked {
			v.LikedBy = existing
			if v.LikeCount > 0 {
				v.LikeCount--
			}
			if err := s.saveVideosLocked(); err != nil {
				return 0, false, err
			}
			return v.LikeCount, false, nil
		}
		v.LikedBy = append(v.LikedBy, userID)
		v.LikeCount++
		if err := s.saveVideosLocked(); err != nil {
			return 0, false, err
		}
		return v.LikeCount, true, nil
	}
	return 0, false, errNotFound
}

func (s *Store) SearchVideos(query, category string) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	category = strings.TrimSpace(category)
	out := []Video{}
	for _, v := range s.videos {
		if q != "" {
			hay := strings.ToLower(v.Title + " " + v.Description + " " + v.Uploader + " " + v.Category)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		if category != "" && v.Category != category {
			continue
		}
		out = append(out, v.Copy())
	}
	if q != "" {
		score := func(v Video) int {
			s := 0
			if strings.Contains(strings.ToLower(v.Title), q) {
				s += 3
			}
			if strings.Contains(strings.ToLower(v.Description), q) {
				s += 1
			}
			if strings.Contains(strings.ToLower(v.Uploader), q) {
				s += 2
			}
			return s
		}
		sort.SliceStable(out, func(i, j int) bool {
			si, sj := score(out[i]), score(out[j])
			if si == sj {
				return out[i].PlayCount > out[j].PlayCount
			}
			return si > sj
		})
	} else {
		sort.SliceStable(out, func(i, j int) bool {
			return parseTime(out[i].CreatedAt).After(parseTime(out[j].CreatedAt))
		})
	}
	return out
}

func (s *Store) Categories() []CategoryStat {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]int{}
	for _, v := range s.videos {
		counts[v.Category]++
	}
	out := make([]CategoryStat, 0, len(counts))
	for name, count := range counts {
		out = append(out, CategoryStat{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) AdminVideos(query string, page, pageSize int) ([]AdminVideoRow, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	rows := make([]AdminVideoRow, 0, len(s.videos))
	for _, v := range s.videos {
		if q != "" {
			hay := strings.ToLower(v.Title + " " + v.Uploader + " " + v.Category + " " + v.VideoFilename)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		rows = append(rows, AdminVideoRow{Video: v.Copy(), CommentTotal: len(s.comments[v.VideoFilename])})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return parseTime(rows[i].CreatedAt).After(parseTime(rows[j].CreatedAt))
	})
	page, pageSize = normalizePage(page, pageSize)
	total := len(rows)
	start, end := pageBounds(total, page, pageSize)
	return rows[start:end], total
}

// ---- Comments ----

func (s *Store) CommentsForVideo(filename string) []Comment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.comments[filename]
	out := make([]Comment, len(list))
	for i, c := range list {
		out[i] = c.Copy()
	}
	return out
}

func (s *Store) CommentsForVideoByUser(filename string, userID int) []Comment {
	list := s.CommentsForVideo(filename)
	out := make([]Comment, len(list))
	for i, c := range list {
		c.Likes = 0
		_ = userID
		out[i] = c
	}
	return out
}

func (s *Store) AddComment(filename string, user User, text string) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Comment{}, errNotFound
	}
	nextID := 0
	for _, c := range s.comments[filename] {
		if c.ID > nextID {
			nextID = c.ID
		}
	}
	c := Comment{
		ID:        nextID + 1,
		VideoID:   filename,
		UserID:    user.ID,
		Username:  user.Username,
		Text:      text,
		CreatedAt: nowString(),
		LikedBy:   []int{},
	}
	s.comments[filename] = append(s.comments[filename], c)
	s.videos[idx].CommentCount = len(s.comments[filename])
	s.videos[idx].UpdatedAt = nowString()
	if err := s.saveCommentsLocked(); err != nil {
		return c, err
	}
	if err := s.saveVideosLocked(); err != nil {
		return c, err
	}
	return c, nil
}

func (s *Store) DeleteComment(filename string, commentID int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.comments[filename]
	idx := -1
	for i := range list {
		if list[i].ID == commentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, errNotFound
	}
	s.comments[filename] = append(list[:idx], list[idx+1:]...)
	if len(s.comments[filename]) == 0 {
		delete(s.comments, filename)
	}
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			s.videos[i].CommentCount = len(s.comments[filename])
			break
		}
	}
	if err := s.saveCommentsLocked(); err != nil {
		return false, err
	}
	return true, s.saveVideosLocked()
}

func (s *Store) ToggleCommentLike(filename string, commentID, userID int) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.comments[filename]
	for i := range list {
		if list[i].ID != commentID {
			continue
		}
		if likedBy, liked := removeInt(list[i].LikedBy, userID); liked {
			list[i].LikedBy = likedBy
			if list[i].Likes > 0 {
				list[i].Likes--
			}
		} else {
			list[i].LikedBy = append(list[i].LikedBy, userID)
			list[i].Likes++
		}
		s.comments[filename] = list
		if err := s.saveCommentsLocked(); err != nil {
			return Comment{}, err
		}
		return list[i].Copy(), nil
	}
	return Comment{}, errNotFound
}

func (s *Store) AdminComments(query string, page, pageSize int) ([]AdminCommentRow, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	titles := map[string]string{}
	for _, v := range s.videos {
		titles[v.VideoFilename] = v.Title
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rows := []AdminCommentRow{}
	for filename, list := range s.comments {
		for _, c := range list {
			if q != "" {
				hay := strings.ToLower(c.Text + " " + c.Username + " " + filename + " " + titles[filename])
				if !strings.Contains(hay, q) {
					continue
				}
			}
			rows = append(rows, AdminCommentRow{Comment: c.Copy(), VideoTitle: titles[filename], VideoID: filename})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return parseTime(rows[i].Comment.CreatedAt).After(parseTime(rows[j].Comment.CreatedAt))
	})
	page, pageSize = normalizePage(page, pageSize)
	total := len(rows)
	start, end := pageBounds(total, page, pageSize)
	return rows[start:end], total
}

// ---- Stats & Config ----

func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := Stats{TotalUsers: len(s.users), TotalVideos: len(s.videos)}
	for _, list := range s.comments {
		st.TotalComments += len(list)
	}
	today := time.Now().Format("2006-01-02")
	for _, v := range s.videos {
		if strings.HasPrefix(v.CreatedAt, today) {
			st.TodayUploads++
		}
		st.TotalPlays += v.PlayCount
		st.TotalLikes += v.LikeCount
		st.TotalStorage += v.VideoSize + v.CoverSize
	}
	return st
}

func (s *Store) Config() SystemConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config
}

func (s *Store) UpdateTitle(title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config.Title = title
	return s.saveConfigLocked()
}

// UpdateWebDAV validates settings, preserves the stored password when the
// submitted password is blank, and persists the unified WebDAV config.
func (s *Store) UpdateWebDAV(cfg WebDAVConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg.Normalize()
	if cfg.Password == "" {
		cfg.Password = s.config.WebDAV.Password
	}
	if cfg.URL != "" || cfg.Enabled {
		if cfg.Validate() != nil {
			return errInvalidWebDAVURL
		}
	}
	s.config.WebDAV = cfg
	return s.saveConfigLocked()
}

// UpdateSettings updates the title and the shared WebDAV configuration in one
// atomic write after validating both.
func (s *Store) UpdateSettings(title string, cfg WebDAVConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg.Normalize()
	if cfg.Password == "" {
		cfg.Password = s.config.WebDAV.Password
	}
	if cfg.URL != "" || cfg.Enabled {
		if cfg.Validate() != nil {
			return errInvalidWebDAVURL
		}
	}
	s.config.Title = title
	s.config.WebDAV = cfg
	return s.saveConfigLocked()
}

// ---- Validation & pagination helpers ----

func isAllowedCategory(category string) bool {
	for _, c := range allowedCategories {
		if c == category {
			return true
		}
	}
	return false
}

func encodeJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func normalizePage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func pageBounds(total, page, pageSize int) (int, int) {
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	if start < 0 {
		start = 0
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return start, end
}

func totalPages(total, pageSize int) int {
	if total <= 0 || pageSize <= 0 {
		return 1
	}
	return (total + pageSize - 1) / pageSize
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }
