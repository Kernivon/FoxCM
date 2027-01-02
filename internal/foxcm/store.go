package foxcm

import (
	"database/sql"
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
	errCdifitIDMissing  = errors.New("Cdifit 未返回用户标识")
	errCdifitIDConflict = errors.New("该 Cdifit 用户标识已绑定到其他账号")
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
	mu            sync.RWMutex
	dataDir       string
	cdifitBaseURL string
	db            *sql.DB
	users         []User
	videos        []Video
	comments      map[string][]Comment
	danmaku       map[string][]Danmaku
	config        SystemConfig
	coinTx        []CoinTransaction
	// Monotonic id sources, rebuilt on load so appending a comment or a
	// danmaku never needs to scan the whole collection.
	commentSeq map[string]int
	danmakuSeq int64
}

func NewStore(dataDir string) *Store {
	s := &Store{
		dataDir:    dataDir,
		comments:   map[string][]Comment{},
		danmaku:    map[string][]Danmaku{},
		commentSeq: map[string]int{},
		config:     SystemConfig{Title: "FoxCM"},
	}
	s.config.WebDAV.Root = DefaultWebDAVRoot
	return s
}

// initSequencesLocked prepares the id counters from the loaded data.
func (s *Store) initSequencesLocked() {
	if s.commentSeq == nil {
		s.commentSeq = map[string]int{}
	}
	for filename, list := range s.comments {
		maxID := s.commentSeq[filename]
		for _, c := range list {
			if c.ID > maxID {
				maxID = c.ID
			}
		}
		s.commentSeq[filename] = maxID
	}
	for _, list := range s.danmaku {
		for _, item := range list {
			if item.ID > s.danmakuSeq {
				s.danmakuSeq = item.ID
			}
		}
	}
}

// SetCdifitBaseURL sets the public Cdifit origin used to derive avatar URLs.
// It must be called before serving requests.
func (s *Store) SetCdifitBaseURL(baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cdifitBaseURL = strings.TrimSpace(baseURL)
}

// avatarURLForUser returns the direct Cdifit avatar endpoint for canonical
// Cdifit identities. Stored profile picture URLs are intentionally ignored so
// existing accounts get the same direct URL without logging in again.
func (s *Store) avatarURLForUser(u User) string {
	if direct := cdifitAvatarURL(s.cdifitBaseURL, u.ID); direct != "" {
		return direct
	}
	return u.AvatarURLPath()
}

func (s *Store) withResolvedAvatar(u User) User {
	u.AvatarURL = s.avatarURLForUser(u)
	return u
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDatabaseLocked(); err != nil {
		return err
	}
	initialized, err := s.databaseInitializedLocked()
	if err != nil {
		return err
	}
	if initialized {
		if err := s.loadFromDatabaseLocked(); err != nil {
			return err
		}
		s.initSequencesLocked()
		s.backfillTopicsLocked()
		return nil
	}
	// One-time migration: import the legacy JSON files, normalise identities
	// through the existing loaders, then commit the complete snapshot into
	// SQLite. The JSON files are left untouched as a recovery backup.
	legacyUsers, _, err := s.loadUsersLocked()
	if err != nil {
		return err
	}
	if _, err := s.loadVideosLocked(legacyUsers); err != nil {
		return err
	}
	if _, err := s.loadCommentsLocked(legacyUsers); err != nil {
		return err
	}
	if err := s.loadConfigLocked(); err != nil {
		return err
	}
	if err := s.loadCoinTransactionsLocked(); err != nil {
		return err
	}
	// Danmaku began with SQLite; an optional legacy JSON snapshot is accepted
	// for forward compatibility with early preview builds.
	if _, err := readJSONFile(filepath.Join(s.dataDir, "danmaku.json"), &s.danmaku); err != nil {
		return err
	}
	if s.danmaku == nil {
		s.danmaku = map[string][]Danmaku{}
	}
	if err := s.saveAllLocked(); err != nil {
		return err
	}
	s.initSequencesLocked()
	s.backfillTopicsLocked()
	log.Printf("已将旧 JSON 数据迁移到 SQLite 数据库：%s（原 JSON 文件保留为备份）", filepath.Join(s.dataDir, sqliteDatabaseFile))
	return nil
}

// Close releases the SQLite connection. It is safe to call more than once.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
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

func (s *Store) loadUsersLocked() (map[string]string, bool, error) {
	path := filepath.Join(s.dataDir, "users.json")
	found, err := readJSONFile(path, &s.users)
	if err != nil {
		return nil, false, err
	}
	if !found {
		// Earlier versions stored the account list in user.json.
		if _, err := readJSONFile(filepath.Join(s.dataDir, "user.json"), &s.users); err != nil {
			return nil, false, err
		}
	}
	legacyUsers := map[string]string{}
	changed := false
	for i := range s.users {
		u := &s.users[i]
		u.Username = strings.TrimSpace(u.Username)
		u.Email = strings.ToLower(strings.TrimSpace(u.Email))
		if u.legacyNumericID != "" {
			legacyUsers[u.legacyNumericID] = u.ID
		}
		if u.legacyFormat || u.ID == "" {
			changed = true
		}
		u.legacyNumericID = ""
		u.legacyFormat = false
		if u.ID == "" {
			// Keep severely damaged records addressable without ever using a
			// display name as the identity. The next Cdifit login heals it.
			u.ID = fmt.Sprintf("legacy-unknown-%d", i+1)
		}
	}
	return legacyUsers, changed, nil
}

func mapLegacyUserID(id string, legacyUsers map[string]string) string {
	if mapped, ok := legacyUsers[id]; ok && mapped != "" {
		return mapped
	}
	return id
}

func mapLegacyUserIDs(ids []string, legacyUsers map[string]string) ([]string, bool) {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	changed := false
	for _, id := range ids {
		mapped := mapLegacyUserID(id, legacyUsers)
		if mapped != id {
			changed = true
		}
		if mapped == "" || seen[mapped] {
			changed = true
			continue
		}
		seen[mapped] = true
		out = append(out, mapped)
	}
	return out, changed
}

func (s *Store) loadVideosLocked(legacyUsers map[string]string) (bool, error) {
	if _, err := readJSONFile(filepath.Join(s.dataDir, "videos.json"), &s.videos); err != nil {
		return false, err
	}
	changed := false
	usedFCV := map[string]bool{}
	for i := range s.videos {
		v := &s.videos[i]
		if mapped := mapLegacyUserID(v.UserID, legacyUsers); mapped != v.UserID {
			v.UserID = mapped
			changed = true
		}
		likedBy, likedChanged := mapLegacyUserIDs(v.LikedBy, legacyUsers)
		v.LikedBy = likedBy
		if likedChanged {
			v.LikeCount = len(v.LikedBy)
			changed = true
		}
		favoritedBy, favoriteChanged := mapLegacyUserIDs(v.FavoritedBy, legacyUsers)
		v.FavoritedBy = favoritedBy
		if favoriteChanged || v.FavoriteCount != len(v.FavoritedBy) {
			v.FavoriteCount = len(v.FavoritedBy)
			changed = true
		}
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
		id := strings.ToUpper(strings.TrimSpace(v.FCVID))
		if id != "" && usedFCV[id] {
			id = ""
		}
		if id == "" {
			for attempt := 0; attempt < 8; attempt++ {
				candidate, err := newFCVID()
				if err != nil {
					return false, err
				}
				if !usedFCV[candidate] {
					id = candidate
					break
				}
			}
			if id == "" {
				return false, errors.New("无法为旧视频生成唯一的 FCV ID")
			}
		}
		usedFCV[id] = true
		if v.FCVID != id {
			v.FCVID = id
			changed = true
		}
	}
	return changed, nil
}

func (s *Store) loadCommentsLocked(legacyUsers map[string]string) (bool, error) {
	s.comments = map[string][]Comment{}
	if _, err := readJSONFile(filepath.Join(s.dataDir, "comments.json"), &s.comments); err != nil {
		return false, err
	}
	if s.comments == nil {
		s.comments = map[string][]Comment{}
	}
	changed := false
	for filename, list := range s.comments {
		for i := range list {
			c := &list[i]
			if mapped := mapLegacyUserID(c.UserID, legacyUsers); mapped != c.UserID {
				c.UserID = mapped
				changed = true
			}
			likedBy, likedChanged := mapLegacyUserIDs(c.LikedBy, legacyUsers)
			c.LikedBy = likedBy
			if likedChanged {
				c.Likes = len(c.LikedBy)
				changed = true
			}
		}
		s.comments[filename] = list
	}
	return changed, nil
}

func (s *Store) loadConfigLocked() error {
	path := filepath.Join(s.dataDir, "system.json")
	var file systemConfigFile
	found, err := readJSONFile(path, &file)
	if err != nil {
		return err
	}
	if !found {
		s.config = SystemConfig{Title: "FoxCM", WebDAV: WebDAVConfig{Root: DefaultWebDAVRoot}, Cloudreve: CloudreveConfig{Root: DefaultCloudreveRoot}, Coins: DefaultCoinConfig()}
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
	coins := file.Coins
	coins.Normalize()
	if !coins.Valid() {
		log.Printf("警告: 现有金币配置无效，已恢复默认值")
		coins = DefaultCoinConfig()
	}
	s.config = SystemConfig{Title: title, WebDAV: dav, Cloudreve: CloudreveConfig{Root: DefaultCloudreveRoot}, Coins: coins}
	return nil
}

// ---- Users ----

func (s *Store) Users() []User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]User(nil), s.users...)
	for i := range out {
		out[i] = s.withResolvedAvatar(out[i])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) UserByID(id string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return User{}, false
	}
	for _, u := range s.users {
		if u.ID == id {
			return s.withResolvedAvatar(u), true
		}
	}
	return User{}, false
}

func (s *Store) UserByUsername(username string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.users {
		if strings.EqualFold(u.Username, username) {
			return s.withResolvedAvatar(u), true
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

func (s *Store) uniqueUsernameLocked(desired string, skipID string) string {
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
	identity := strings.TrimSpace(info.ID)
	if identity == "" {
		return User{}, errCdifitIDMissing
	}
	idx := -1
	for i := range s.users {
		if s.users[i].ID == identity {
			idx = i
			break
		}
	}
	// Prefer an existing canonical identity over an email match. A later
	// profile response may legitimately change the account email, and it must
	// never collide with another legacy row that happens to share that email.
	if idx < 0 && email != "" {
		for i := range s.users {
			if strings.EqualFold(s.users[i].Email, email) {
				idx = i
				break
			}
		}
	}
	now := nowString()
	var user User
	idChanged := false
	if idx < 0 {
		user = User{
			ID:        identity,
			Email:     email,
			IsAdmin:   (len(s.users) == 0 && len(adminEmails) == 0) || adminEmails[email],
			AvatarURL: s.avatarURLForUser(User{ID: identity}),
			CreatedAt: now,
			LastLogin: now,
		}
		user.Username = s.uniqueUsernameLocked(sanitizeUsername(info.Username, email), "")
		s.users = append(s.users, user)
	} else {
		oldID := s.users[idx].ID
		if oldID != identity {
			for i := range s.users {
				if i != idx && s.users[i].ID == identity {
					return User{}, errCdifitIDConflict
				}
			}
			s.reassignUserIDLocked(oldID, identity)
			s.users[idx].ID = identity
			idChanged = true
		}
		user = s.users[idx]
		if email != "" {
			user.Email = email
		}
		desired := sanitizeUsername(info.Username, user.Email)
		if desired != "" && !strings.EqualFold(desired, user.Username) {
			user.Username = s.uniqueUsernameLocked(desired, user.ID)
		}
		if adminEmails[strings.ToLower(user.Email)] {
			user.IsAdmin = true
		}
		// Avatar addresses are derived from the Cdifit account identifier.
		// Ignore stale stored URLs, including older userinfo picture values.
		user.AvatarURL = s.avatarURLForUser(user)
		user.LastLogin = now
		s.users[idx] = user
	}
	if idChanged {
		if err := s.saveVideosLocked(); err != nil {
			return user, err
		}
		if err := s.saveCommentsLocked(); err != nil {
			return user, err
		}
		if err := s.saveDanmakuLocked(); err != nil {
			return user, err
		}
		if err := s.saveCoinTransactionsLocked(); err != nil {
			return user, err
		}
	}
	if err := s.saveUsersLocked(); err != nil {
		return user, err
	}
	return user, nil
}

// reassignUserIDLocked rewrites every ownership and like reference when a
// legacy account is healed to its Cdifit cdifit_id.
func (s *Store) reassignUserIDLocked(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	for i := range s.videos {
		v := &s.videos[i]
		if v.UserID == oldID {
			v.UserID = newID
		}
		if likedBy, changed := reassignUserReferences(v.LikedBy, oldID, newID); changed {
			v.LikedBy = likedBy
			v.LikeCount = len(likedBy)
		}
		if favoritedBy, changed := reassignUserReferences(v.FavoritedBy, oldID, newID); changed {
			v.FavoritedBy = favoritedBy
			v.FavoriteCount = len(favoritedBy)
		}
	}
	for filename, list := range s.comments {
		for i := range list {
			c := &list[i]
			if c.UserID == oldID {
				c.UserID = newID
			}
			if likedBy, changed := reassignUserReferences(c.LikedBy, oldID, newID); changed {
				c.LikedBy = likedBy
				c.Likes = len(likedBy)
			}
		}
		s.comments[filename] = list
	}
	for i := range s.videos {
		if tippedBy, changed := reassignUserReferences(s.videos[i].TippedBy, oldID, newID); changed {
			s.videos[i].TippedBy = tippedBy
		}
	}
	for filename, list := range s.danmaku {
		for i := range list {
			if list[i].UserID == oldID {
				list[i].UserID = newID
			}
		}
		s.danmaku[filename] = list
	}
	for i := range s.coinTx {
		if s.coinTx[i].UserID == oldID {
			s.coinTx[i].UserID = newID
		}
	}
}

func reassignUserReferences(ids []string, oldID, newID string) ([]string, bool) {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	changed := false
	for _, id := range ids {
		mapped := id
		if mapped == oldID {
			mapped = newID
		}
		if mapped != id {
			changed = true
		}
		if mapped == "" || seen[mapped] {
			changed = true
			continue
		}
		seen[mapped] = true
		out = append(out, mapped)
	}
	return out, changed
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

func (s *Store) SetAdmin(id string, isAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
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

func (s *Store) SetUserPlayerPrefs(id, prefs string) error {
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
	old := s.users[idx].PlayerPrefs
	s.users[idx].PlayerPrefs = prefs
	if err := s.saveUsersLocked(); err != nil {
		s.users[idx].PlayerPrefs = old
		return err
	}
	return nil
}

type DeleteUserResult struct {
	DeletedVideos []Video
	AvatarFile    string
}

func removeString(list []string, target string) ([]string, bool) {
	out := make([]string, 0, len(list))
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

func (s *Store) DeleteUser(id string, deleteContent bool, actorID string) (DeleteUserResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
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
			delete(s.danmaku, v.VideoFilename)
			continue
		}
		keptVideos = append(keptVideos, v)
	}
	for filename, list := range s.danmaku {
		filtered := make([]Danmaku, 0, len(list))
		for _, item := range list {
			if item.UserID != id {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			delete(s.danmaku, filename)
		} else {
			s.danmaku[filename] = filtered
		}
	}
	s.videos = keptVideos

	for filename, list := range s.comments {
		filtered := make([]Comment, 0, len(list))
		for _, c := range list {
			if c.UserID == id {
				continue
			}
			if _, removed := removeString(c.LikedBy, id); removed && c.Likes > 0 {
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
		if _, removed := removeString(v.LikedBy, id); removed && v.LikeCount > 0 {
			v.LikeCount--
		}
		if _, removed := removeString(v.FavoritedBy, id); removed && v.FavoriteCount > 0 {
			v.FavoriteCount--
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
	if err := s.saveDanmakuLocked(); err != nil {
		return result, err
	}
	if s.db != nil {
		// Feature tables live only in SQLite; drop the removed account's rows so
		// no orphaned playlists, history, notifications or sessions remain.
		for _, step := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM playlist_videos WHERE playlist_id IN (SELECT id FROM playlists WHERE user_id = ?)`, []any{id}},
			{`DELETE FROM playlists WHERE user_id = ?`, []any{id}},
			{`DELETE FROM watch_history WHERE user_id = ?`, []any{id}},
			{`DELETE FROM notifications WHERE user_id = ? OR from_user_id = ?`, []any{id, id}},
			{`DELETE FROM session_flashes WHERE session_id IN (SELECT id FROM sessions WHERE user_id = ?)`, []any{id}},
			{`DELETE FROM sessions WHERE user_id = ?`, []any{id}},
		} {
			if _, err := s.db.Exec(step.query, step.args...); err != nil {
				log.Printf("清理用户 %s 的关联数据失败: %v", id, err)
			}
		}
	}
	return result, nil
}

func (s *Store) UpdateAvatar(userID string, filename string) (string, error) {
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
	counts := map[string]int{}
	for _, v := range s.videos {
		counts[v.UserID]++
	}
	for _, u := range s.users {
		if q != "" {
			hay := strings.ToLower(fmt.Sprintf("%s %s %s", u.ID, u.Username, u.Email))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		rows = append(rows, AdminUserRow{User: s.withResolvedAvatar(u), VideoCount: counts[u.ID]})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	page, pageSize = normalizePage(page, pageSize)
	total := len(rows)
	start, end := pageBounds(total, page, pageSize)
	return rows[start:end], total
}

// ---- Videos ----

// videoIndexLocked resolves a canonical public FCV ID first, then legacy media
// identifiers. Comments remain keyed by the immutable media filename.
func (s *Store) videoIndexLocked(id string) int {
	id = strings.TrimSpace(id)
	if id == "" {
		return -1
	}
	for i := range s.videos {
		if s.videos[i].FCVID != "" && s.videos[i].FCVID == id {
			return i
		}
	}
	for i := range s.videos {
		if s.videos[i].VideoFilename == id {
			return i
		}
	}
	for i := range s.videos {
		if s.videos[i].UUID != "" && s.videos[i].UUID == id {
			return i
		}
	}
	for i := range s.videos {
		if s.videos[i].FCVID != "" && strings.EqualFold(s.videos[i].FCVID, id) {
			return i
		}
	}
	return -1
}

func (s *Store) GetVideo(filename string) (Video, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx := s.videoIndexLocked(filename); idx >= 0 {
		return s.videos[idx].Copy(), true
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

// ListVideosSorted returns copies in the requested order: hot, newest, likes, favorites, views.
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
	case "favorites":
		sort.SliceStable(out, func(i, j int) bool { return out[i].FavoriteCount > out[j].FavoriteCount })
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
	case "newest", "likes", "favorites", "views", "hot":
		return value
	default:
		return "hot"
	}
}

// FavoriteVideos returns the videos the user has saved, newest saved first
// (most recently uploaded first when no separate bookmark timestamp exists).
func (s *Store) FavoriteVideos(userID string) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Video{}
	for _, v := range s.videos {
		if v.IsFavoritedBy(userID) {
			out = append(out, v.Copy())
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return parseTime(out[i].CreatedAt).After(parseTime(out[j].CreatedAt))
	})
	return out
}

func (s *Store) UserVideos(userID string) []Video {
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
	if strings.TrimSpace(v.FCVID) == "" {
		for attempt := 0; attempt < 8; attempt++ {
			candidate, err := newFCVID()
			if err != nil {
				return err
			}
			if s.videoIndexLocked(candidate) < 0 {
				v.FCVID = candidate
				break
			}
		}
		if v.FCVID == "" {
			return errors.New("无法生成唯一的 FCV ID")
		}
	}
	for _, existing := range s.videos {
		if existing.VideoFilename == v.VideoFilename {
			return errors.New("视频文件名已存在")
		}
		if existing.FCVID != "" && strings.EqualFold(existing.FCVID, v.FCVID) {
			return errors.New("FCV ID 已存在")
		}
	}
	s.videos = append(s.videos, v.Copy())
	if err := s.saveVideoLocked(s.videos[len(s.videos)-1]); err != nil {
		s.videos = s.videos[:len(s.videos)-1]
		return err
	}
	if err := s.syncVideoTopicsLocked(v); err != nil {
		log.Printf("同步视频话题失败: %v", err)
	}
	return nil
}

func (s *Store) UpdateVideo(filename, title, description, category string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return Video{}, errNotFound
	}
	// Legacy videos may already carry a category that is no longer offered for
	// new uploads (for example "动画" from older installations / seed data).
	// Keeping that category unchanged must stay possible, while switching to
	// an unknown category is still rejected.
	if category != s.videos[idx].Category && !isAllowedCategory(category) {
		return Video{}, errInvalidCategory
	}
	s.videos[idx].Title = title
	s.videos[idx].Description = description
	s.videos[idx].Category = category
	s.videos[idx].UpdatedAt = nowString()
	if err := s.saveVideoLocked(s.videos[idx]); err != nil {
		return Video{}, err
	}
	if err := s.syncVideoTopicsLocked(s.videos[idx]); err != nil {
		log.Printf("同步视频话题失败: %v", err)
	}
	return s.videos[idx].Copy(), nil
}

// DeleteVideo removes a record and its comments, returning the deleted video
// so the caller can clean up media files.
func (s *Store) DeleteVideo(filename string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return Video{}, errNotFound
	}
	v := s.videos[idx].Copy()
	s.videos = append(s.videos[:idx], s.videos[idx+1:]...)
	delete(s.comments, v.VideoFilename)
	delete(s.danmaku, v.VideoFilename)
	if err := s.saveVideosLocked(); err != nil {
		return v, err
	}
	if err := s.saveCommentsLocked(); err != nil {
		return v, err
	}
	if err := s.saveDanmakuLocked(); err != nil {
		return v, err
	}
	// Newer feature tables reference the video by its public id or filename.
	for _, query := range []string{
		`DELETE FROM watch_history WHERE video_id = ?`,
		`DELETE FROM playlist_videos WHERE video_id = ?`,
		`DELETE FROM reports WHERE video_id = ?`,
		`DELETE FROM topic_links WHERE video_filename = ?`,
	} {
		if _, err := s.db.Exec(query, v.VideoFilename); err != nil {
			log.Printf("清理视频关联数据失败: %v", err)
		}
		if v.PublicID() != v.VideoFilename {
			if _, err := s.db.Exec(query, v.PublicID()); err != nil {
				log.Printf("清理视频关联数据失败: %v", err)
			}
		}
	}
	return v, nil
}

func (s *Store) RecordPlay(filename string) (Video, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return Video{}, errNotFound
	}
	v := &s.videos[idx]
	v.PlayCount++
	days := time.Since(parseTime(v.CreatedAt)).Hours() / 24
	if days < 1 {
		days = 1
	}
	v.ViewsPerDay = int(float64(v.PlayCount) / days)
	v.UpdatedAt = nowString()
	if err := s.saveVideoLocked(*v); err != nil {
		return Video{}, err
	}
	return v.Copy(), nil
}

// ToggleVideoLike adds or removes a like for the user and keeps LikeCount in
// sync, preventing repeated likes of the same video.
func (s *Store) ToggleVideoLike(filename string, userID string) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return 0, false, errNotFound
	}
	v := &s.videos[idx]
	if existing, liked := removeString(v.LikedBy, userID); liked {
		v.LikedBy = existing
		if v.LikeCount > 0 {
			v.LikeCount--
		}
		if err := s.saveVideoLocked(*v); err != nil {
			return 0, false, err
		}
		return v.LikeCount, false, nil
	}
	v.LikedBy = append(v.LikedBy, userID)
	v.LikeCount++
	if err := s.saveVideoLocked(*v); err != nil {
		return 0, false, err
	}
	return v.LikeCount, true, nil
}

// ToggleVideoFavorite saves or removes a video for the user and keeps
// FavoriteCount in sync with the unique user IDs.
func (s *Store) ToggleVideoFavorite(filename string, userID string) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return 0, false, errNotFound
	}
	v := &s.videos[idx]
	if existing, favorite := removeString(v.FavoritedBy, userID); favorite {
		v.FavoritedBy = existing
		v.FavoriteCount = len(existing)
		if err := s.saveVideoLocked(*v); err != nil {
			return 0, false, err
		}
		return v.FavoriteCount, false, nil
	}
	v.FavoritedBy = append(v.FavoritedBy, userID)
	v.FavoriteCount = len(v.FavoritedBy)
	if err := s.saveVideoLocked(*v); err != nil {
		return 0, false, err
	}
	return v.FavoriteCount, true, nil
}

func (s *Store) SearchVideos(query, category string) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	category = strings.TrimSpace(category)
	if q != "" {
		if out, ok := s.searchVideosFTSLocked(q, category); ok {
			return out
		}
	}
	return s.searchVideosLikeLocked(q, category)
}

// searchVideosFTSLocked uses the SQLite FTS5 index. The boolean result is
// false when FTS5 is unavailable or the query cannot be handled, so the caller
// can fall back to the LIKE scan.
func (s *Store) searchVideosFTSLocked(q, category string) ([]Video, bool) {
	match := ftsQueryString(q)
	if match == "" || s.db == nil {
		return nil, false
	}
	rows, err := s.db.Query(`SELECT video_filename FROM videos_fts WHERE videos_fts MATCH ? ORDER BY rank LIMIT 500`, match)
	if err != nil {
		log.Printf("FTS5 搜索失败，回退 LIKE: %v", err)
		return nil, false
	}
	var order []string
	for rows.Next() {
		var filename string
		if err := rows.Scan(&filename); err != nil {
			rows.Close()
			log.Printf("读取 FTS5 搜索结果失败，回退 LIKE: %v", err)
			return nil, false
		}
		order = append(order, filename)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		log.Printf("读取 FTS5 搜索结果失败，回退 LIKE: %v", err)
		return nil, false
	}
	rows.Close()
	byName := make(map[string]int, len(s.videos))
	for i, v := range s.videos {
		byName[v.VideoFilename] = i
	}
	out := make([]Video, 0, len(order))
	for _, filename := range order {
		i, ok := byName[filename]
		if !ok {
			continue
		}
		v := s.videos[i]
		if category != "" && v.Category != category {
			continue
		}
		out = append(out, v.Copy())
	}
	return out, true
}

func (s *Store) searchVideosLikeLocked(q, category string) []Video {
	out := []Video{}
	for _, v := range s.videos {
		if q != "" {
			hay := strings.ToLower(v.Title + " " + v.Description + " " + v.Uploader + " " + v.Category + " " + v.FCVID + " " + v.UUID + " " + v.VideoFilename)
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
			if strings.Contains(strings.ToLower(v.FCVID), q) {
				s += 5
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
			hay := strings.ToLower(v.Title + " " + v.Uploader + " " + v.Category + " " + v.FCVID + " " + v.UUID + " " + v.VideoFilename)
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
	idx := s.videoIndexLocked(filename)
	if idx >= 0 {
		filename = s.videos[idx].VideoFilename
	}
	list := s.comments[filename]
	avatars := make(map[string]string, len(s.users))
	for _, u := range s.users {
		avatars[u.ID] = s.avatarURLForUser(u)
	}
	out := make([]Comment, len(list))
	for i, c := range list {
		out[i] = c.Copy()
		if c.UserID != "" {
			if avatar, ok := avatars[c.UserID]; ok {
				out[i].AvatarURL = avatar
			}
		}
	}
	return out
}

func (s *Store) AddComment(filename string, user User, text string) (Comment, error) {
	return s.AddReplyComment(filename, user, text, 0)
}

// AddReplyComment appends a comment. When parentID is non-zero the new
// comment is a reply to that top-level comment and records the replied user.
func (s *Store) AddReplyComment(filename string, user User, text string, parentID int) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return Comment{}, errNotFound
	}
	filename = s.videos[idx].VideoFilename
	replyTo := ""
	if parentID > 0 {
		found := false
		for _, existing := range s.comments[filename] {
			if existing.ID == parentID {
				found = true
				replyTo = existing.Username
				break
			}
		}
		if !found {
			return Comment{}, errors.New("回复的评论不存在或已被删除")
		}
	}
	nextID := s.commentSeq[filename] + 1
	c := Comment{
		ID:        nextID,
		VideoID:   filename,
		UserID:    user.ID,
		Username:  user.Username,
		Text:      text,
		CreatedAt: nowString(),
		LikedBy:   []string{},
		ParentID:  parentID,
		ReplyTo:   replyTo,
	}
	oldList := s.comments[filename]
	oldVideo := s.videos[idx]
	s.comments[filename] = append(oldList, c)
	s.commentSeq[filename] = nextID
	s.videos[idx].CommentCount = len(s.comments[filename])
	s.videos[idx].UpdatedAt = c.CreatedAt
	// Comments and the denormalised counter are committed together so a failed
	// write cannot leave a comment without its count.
	if err := s.saveWithTransactionLocked(func(tx *sql.Tx) error {
		if err := s.writeCommentsLocked(tx); err != nil {
			return err
		}
		return s.upsertVideoTx(tx, s.videos[idx])
	}); err != nil {
		s.comments[filename] = oldList
		s.videos[idx] = oldVideo
		return Comment{}, err
	}
	s.syncCommentTopicsLocked(filename, c, user)
	return c, nil
}

func (s *Store) DeleteComment(filename string, commentID int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	videoIdx := s.videoIndexLocked(filename)
	if videoIdx < 0 {
		return false, errNotFound
	}
	filename = s.videos[videoIdx].VideoFilename
	list := s.comments[filename]
	exists := false
	for i := range list {
		if list[i].ID == commentID {
			exists = true
			break
		}
	}
	if !exists {
		return false, errNotFound
	}
	// Removing a comment also removes its direct replies.
	kept := make([]Comment, 0, len(list))
	removedIDs := make([]any, 0, 2)
	for _, c := range list {
		if c.ID == commentID || c.ParentID == commentID {
			removedIDs = append(removedIDs, fmt.Sprintf("%d", c.ID))
			continue
		}
		kept = append(kept, c)
	}
	s.comments[filename] = kept
	if s.db != nil && len(removedIDs) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(removedIDs)), ",")
		args := append([]any{filename}, removedIDs...)
		_, _ = s.db.Exec(`DELETE FROM reports WHERE target_type = 'comment' AND video_id = ? AND target_id IN (`+marks+`)`, args...)
		_, _ = s.db.Exec(`DELETE FROM topic_links WHERE target_type = 'comment' AND video_filename = ? AND target_id IN (`+marks+`)`, args...)
	}
	videoIdx = -1
	for i := range s.videos {
		if s.videos[i].VideoFilename == filename {
			videoIdx = i
			break
		}
	}
	oldVideo := Video{}
	if videoIdx >= 0 {
		oldVideo = s.videos[videoIdx]
		s.videos[videoIdx].CommentCount = len(kept)
	}
	if err := s.saveWithTransactionLocked(func(tx *sql.Tx) error {
		if err := s.writeCommentsLocked(tx); err != nil {
			return err
		}
		if videoIdx < 0 {
			return nil
		}
		return s.upsertVideoTx(tx, s.videos[videoIdx])
	}); err != nil {
		s.comments[filename] = list
		if videoIdx >= 0 {
			s.videos[videoIdx] = oldVideo
		}
		return false, err
	}
	if len(kept) == 0 {
		delete(s.comments, filename)
	}
	return true, nil
}

func (s *Store) ToggleCommentLike(filename string, commentID int, userID string) (Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	videoIdx := s.videoIndexLocked(filename)
	if videoIdx < 0 {
		return Comment{}, errNotFound
	}
	filename = s.videos[videoIdx].VideoFilename
	list := s.comments[filename]
	for i := range list {
		if list[i].ID != commentID {
			continue
		}
		if likedBy, liked := removeString(list[i].LikedBy, userID); liked {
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
	publicIDs := map[string]string{}
	searchText := map[string]string{}
	for _, v := range s.videos {
		titles[v.VideoFilename] = v.Title
		publicIDs[v.VideoFilename] = v.PublicID()
		searchText[v.VideoFilename] = strings.ToLower(v.FCVID + " " + v.UUID + " " + v.VideoFilename)
	}
	q := strings.ToLower(strings.TrimSpace(query))
	rows := []AdminCommentRow{}
	for filename, list := range s.comments {
		for _, c := range list {
			if q != "" {
				hay := strings.ToLower(c.Text + " " + c.Username + " " + filename + " " + titles[filename] + " " + searchText[filename])
				if !strings.Contains(hay, q) {
					continue
				}
			}
			publicID := publicIDs[filename]
			if publicID == "" {
				publicID = filename
			}
			rows = append(rows, AdminCommentRow{Comment: c.Copy(), VideoTitle: titles[filename], VideoID: publicID})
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
	for _, list := range s.danmaku {
		st.TotalDanmaku += len(list)
	}
	today := time.Now().Format("2006-01-02")
	for _, v := range s.videos {
		if strings.HasPrefix(v.CreatedAt, today) {
			st.TodayUploads++
		}
		st.TotalPlays += v.PlayCount
		st.TotalLikes += v.LikeCount
		st.TotalFavorites += v.FavoriteCount
		st.TotalStorage += v.VideoSize + v.CoverSize
	}
	for _, u := range s.users {
		st.CoinsInCirculation += u.Coins
	}
	for _, tx := range s.coinTx {
		if !strings.HasPrefix(tx.CreatedAt, today) {
			continue
		}
		switch tx.Kind {
		case "checkin":
			st.TodayCheckins++
			st.TodayCheckinRewards += tx.Amount
		case "tip_spend":
			st.TodayTips++
		}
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
	old := s.config.Title
	s.config.Title = title
	if err := s.saveConfigLocked(); err != nil {
		s.config.Title = old
		return err
	}
	return nil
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
	old := s.config.WebDAV
	s.config.WebDAV = cfg
	if err := s.saveConfigLocked(); err != nil {
		s.config.WebDAV = old
		return err
	}
	return nil
}

// UpdateSettings updates the title and both media storage configurations in one
// atomic write after validating them. A blank password keeps the stored one.
func (s *Store) UpdateSettings(title string, cfg WebDAVConfig, cr CloudreveConfig) error {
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
	cr.Normalize()
	if cr.Password == "" {
		cr.Password = s.config.Cloudreve.Password
	}
	if cr.BaseURL != "" || cr.Enabled || cr.Email != "" {
		if cr.Validate() != nil {
			return errInvalidCloudreveConfig
		}
	}
	oldTitle, oldWebDAV, oldCloudreve := s.config.Title, s.config.WebDAV, s.config.Cloudreve
	s.config.Title = title
	s.config.WebDAV = cfg
	s.config.Cloudreve = cr
	if err := s.saveConfigLocked(); err != nil {
		s.config.Title, s.config.WebDAV, s.config.Cloudreve = oldTitle, oldWebDAV, oldCloudreve
		return err
	}
	return nil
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
