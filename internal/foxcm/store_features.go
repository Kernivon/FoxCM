package foxcm

import (
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// ---- Moderation ----

func (s *Store) UpdateModerationConfig(cfg ModerationConfig) error {
	cfg.Normalize()
	if !cfg.Valid() {
		return errors.New("内容审核配置无效：时长/分辨率上限超出允许范围或敏感词过多")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.config.Moderation
	s.config.Moderation = cfg
	if err := s.saveConfigLocked(); err != nil {
		s.config.Moderation = prev
		return err
	}
	return nil
}

// ---- Reports ----

var errDuplicateReport = errors.New("你已举报过该内容，请等待处理")

func (s *Store) CreateReport(r Report) (Report, error) {
	r.TargetType = strings.ToLower(strings.TrimSpace(r.TargetType))
	r.TargetID = strings.TrimSpace(r.TargetID)
	r.Reason = strings.TrimSpace(r.Reason)
	r.Detail = strings.TrimSpace(r.Detail)
	switch r.TargetType {
	case "video", "comment", "danmaku":
	default:
		return Report{}, errors.New("不支持的举报类型")
	}
	if r.Reason == "" || len([]rune(r.Reason)) > 100 {
		return Report{}, errors.New("请填写举报原因（不超过 100 字）")
	}
	if len([]rune(r.Detail)) > 500 {
		return Report{}, errors.New("举报说明过长（不超过 500 字）")
	}
	r.Status = "pending"
	r.CreatedAt = nowString()
	s.mu.Lock()
	defer s.mu.Unlock()
	// The target must exist when the report is filed.
	videoID := strings.TrimSpace(r.VideoID)
	if videoID != "" {
		idx := s.videoIndexLocked(videoID)
		if idx < 0 {
			return Report{}, errNotFound
		}
		r.VideoID = s.videos[idx].VideoFilename
		if r.TargetType == "comment" {
			if _, ok := findComment(s.comments[r.VideoID], r.TargetID); !ok {
				return Report{}, errNotFound
			}
		}
		if r.TargetType == "danmaku" {
			found := false
			for _, item := range s.danmaku[r.VideoID] {
				if formatInt64(item.ID) == r.TargetID {
					found = true
					break
				}
			}
			if !found {
				return Report{}, errNotFound
			}
		}
	} else if r.TargetType != "video" {
		return Report{}, errors.New("缺少视频标识")
	}
	if s.db != nil {
		var pending int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM reports WHERE reporter_id = ? AND target_type = ? AND video_id = ? AND target_id = ? AND status = 'pending'`,
			r.ReporterID, r.TargetType, r.VideoID, r.TargetID).Scan(&pending); err != nil {
			return Report{}, err
		}
		if pending > 0 {
			return Report{}, errDuplicateReport
		}
	}
	res, err := s.db.Exec(`INSERT INTO reports(target_type, video_id, target_id, reason, detail,
		reporter_id, reporter_name, status, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
		r.TargetType, r.VideoID, r.TargetID, r.Reason, r.Detail, r.ReporterID, r.ReporterName, r.CreatedAt)
	if err != nil {
		return Report{}, err
	}
	r.ID, _ = res.LastInsertId()
	return r, nil
}

func (s *Store) ListReports(status string, page, pageSize int) ([]Report, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	status = strings.TrimSpace(status)
	where := ""
	args := []any{}
	if status != "" {
		where = " WHERE status = ?"
		args = append(args, status)
	}
	var total int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM reports`+where, args...).Scan(&total)
	page, pageSize = normalizePage(page, pageSize)
	offset := (page - 1) * pageSize
	rows, err := s.db.Query(`SELECT id, target_type, video_id, target_id, reason, detail,
		reporter_id, reporter_name, status, handler_id, handler_name, created_at, handled_at
		FROM reports`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, pageSize, offset)...)
	if err != nil {
		return []Report{}, 0
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var r Report
		if err := rows.Scan(&r.ID, &r.TargetType, &r.VideoID, &r.TargetID, &r.Reason, &r.Detail,
			&r.ReporterID, &r.ReporterName, &r.Status, &r.HandlerID, &r.HandlerName, &r.CreatedAt, &r.HandledAt); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, total
}

func (s *Store) GetReport(id int64) (Report, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var r Report
	err := s.db.QueryRow(`SELECT id, target_type, video_id, target_id, reason, detail,
		reporter_id, reporter_name, status, handler_id, handler_name, created_at, handled_at
		FROM reports WHERE id = ?`, id).Scan(&r.ID, &r.TargetType, &r.VideoID, &r.TargetID, &r.Reason,
		&r.Detail, &r.ReporterID, &r.ReporterName, &r.Status, &r.HandlerID, &r.HandlerName, &r.CreatedAt, &r.HandledAt)
	if err != nil {
		return Report{}, false
	}
	return r, true
}

func (s *Store) UpdateReportStatus(id int64, status string, handler User) error {
	if status != "pending" && status != "resolved" && status != "dismissed" {
		return errors.New("不支持的举报状态")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var handledAt any = nil
	if status != "pending" {
		handledAt = nowString()
	}
	res, err := s.db.Exec(`UPDATE reports SET status = ?, handler_id = ?, handler_name = ?, handled_at = ? WHERE id = ?`,
		status, handler.ID, handler.Username, handledAt, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return errNotFound
	}
	return nil
}

// ---- Notifications ----

func (s *Store) Notify(n Notification) (Notification, error) {
	n.UserID = strings.TrimSpace(n.UserID)
	n.Text = strings.TrimSpace(n.Text)
	if n.UserID == "" || n.Text == "" {
		return Notification{}, errors.New("通知缺少接收者或内容")
	}
	n.CreatedAt = nowString()
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO notifications(user_id, kind, text, link, from_user_id,
		from_username, is_read, created_at) VALUES(?, ?, ?, ?, ?, ?, 0, ?)`,
		n.UserID, n.Kind, n.Text, n.Link, n.FromUserID, n.FromUsername, n.CreatedAt)
	if err != nil {
		return Notification{}, err
	}
	n.ID, _ = res.LastInsertId()
	return n, nil
}

func (s *Store) NotificationsForUser(userID string, limit int) ([]Notification, int) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var unread int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND is_read = 0`, userID).Scan(&unread)
	rows, err := s.db.Query(`SELECT id, user_id, kind, text, link, from_user_id, from_username, is_read, created_at
		FROM notifications WHERE user_id = ? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return []Notification{}, 0
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		var readInt int
		if err := rows.Scan(&n.ID, &n.UserID, &n.Kind, &n.Text, &n.Link, &n.FromUserID, &n.FromUsername, &readInt, &n.CreatedAt); err != nil {
			continue
		}
		n.Read = readInt != 0
		out = append(out, n)
	}
	return out, unread
}

// UnreadNotificationCount returns the number of unread messages for a user.
func (s *Store) UnreadNotificationCount(userID string) int {
	if s == nil || s.db == nil || userID == "" {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var unread int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND is_read = 0`, userID).Scan(&unread)
	return unread
}

func (s *Store) MarkNotificationRead(userID string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE notifications SET is_read = 1 WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

func (s *Store) MarkAllNotificationsRead(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE notifications SET is_read = 1 WHERE user_id = ?`, userID)
	return err
}

// ---- Watch history ----

func (s *Store) SaveWatchHistory(userID, videoKey string, position, duration float64) error {
	if position < 0 {
		position = 0
	}
	if duration < 0 {
		duration = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(videoKey)
	if idx < 0 {
		return errNotFound
	}
	filename := s.videos[idx].VideoFilename
	_, err := s.db.Exec(`INSERT INTO watch_history(user_id, video_id, position_sec, duration_sec, updated_at)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(user_id, video_id) DO UPDATE SET
			position_sec = excluded.position_sec,
			duration_sec = excluded.duration_sec,
			updated_at = excluded.updated_at`,
		userID, filename, position, duration, nowString())
	return err
}

func (s *Store) WatchHistoryForUser(userID string, limit int) []WatchHistory {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT video_id, position_sec, duration_sec, updated_at
		FROM watch_history WHERE user_id = ? ORDER BY updated_at DESC, rowid DESC LIMIT ?`, userID, limit)
	if err != nil {
		return []WatchHistory{}
	}
	defer rows.Close()
	out := []WatchHistory{}
	for rows.Next() {
		var h WatchHistory
		h.UserID = userID
		if err := rows.Scan(&h.VideoID, &h.Position, &h.Duration, &h.UpdatedAt); err != nil {
			continue
		}
		idx := s.videoIndexLocked(h.VideoID)
		if idx < 0 {
			continue
		}
		v := s.videos[idx].Copy()
		h.Video = &v
		h.VideoID = v.VideoFilename
		out = append(out, h)
	}
	return out
}

func (s *Store) WatchHistoryFor(userID, videoKey string) (WatchHistory, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx := s.videoIndexLocked(videoKey)
	if idx < 0 {
		return WatchHistory{}, false
	}
	filename := s.videos[idx].VideoFilename
	var h WatchHistory
	h.UserID = userID
	h.VideoID = filename
	err := s.db.QueryRow(`SELECT position_sec, duration_sec, updated_at FROM watch_history
		WHERE user_id = ? AND video_id = ?`, userID, filename).Scan(&h.Position, &h.Duration, &h.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return WatchHistory{}, false
	}
	v := s.videos[idx].Copy()
	h.Video = &v
	return h, true
}

// ---- Playlists ----

func (s *Store) CreatePlaylist(p Playlist) (Playlist, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	if p.Name == "" || len([]rune(p.Name)) > 60 {
		return Playlist{}, errors.New("播放列表名称不能为空且不超过 60 字")
	}
	if len([]rune(p.Description)) > 300 {
		return Playlist{}, errors.New("播放列表简介不超过 300 字")
	}
	now := nowString()
	p.CreatedAt, p.UpdatedAt = now, now
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlists WHERE user_id = ?`, p.UserID).Scan(&count)
	if count >= 100 {
		return Playlist{}, errors.New("每位用户最多创建 100 个播放列表")
	}
	res, err := s.db.Exec(`INSERT INTO playlists(user_id, username, name, description, is_public, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)`, p.UserID, p.Username, p.Name, p.Description, boolToInt(p.IsPublic), now, now)
	if err != nil {
		return Playlist{}, err
	}
	p.ID, _ = res.LastInsertId()
	return p, nil
}

func (s *Store) GetPlaylist(id int64) (Playlist, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var p Playlist
	var pub int
	err := s.db.QueryRow(`SELECT id, user_id, username, name, description, is_public, created_at, updated_at
		FROM playlists WHERE id = ?`, id).Scan(&p.ID, &p.UserID, &p.Username, &p.Name, &p.Description, &pub, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Playlist{}, false
	}
	p.IsPublic = pub != 0
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlist_videos WHERE playlist_id = ?`, id).Scan(&p.VideoCount)
	return p, true
}

func (s *Store) PlaylistsForUser(userID string) []Playlist {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// The SQLite pool is limited to a single connection, so the video count
	// must be part of the same statement: issuing a second query while the
	// rows cursor is still open would wait for the connection to be released.
	rows, err := s.db.Query(`SELECT p.id, p.user_id, p.username, p.name, p.description, p.is_public,
		p.created_at, p.updated_at,
		(SELECT COUNT(*) FROM playlist_videos pv WHERE pv.playlist_id = p.id)
		FROM playlists p WHERE p.user_id = ? ORDER BY p.updated_at DESC, p.id DESC`, userID)
	if err != nil {
		return []Playlist{}
	}
	defer rows.Close()
	out := []Playlist{}
	for rows.Next() {
		var p Playlist
		var pub int
		if err := rows.Scan(&p.ID, &p.UserID, &p.Username, &p.Name, &p.Description, &pub,
			&p.CreatedAt, &p.UpdatedAt, &p.VideoCount); err != nil {
			continue
		}
		p.IsPublic = pub != 0
		out = append(out, p)
	}
	return out
}

func (s *Store) UpdatePlaylist(p Playlist, actorID string) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	if p.Name == "" || len([]rune(p.Name)) > 60 || len([]rune(p.Description)) > 300 {
		return errors.New("播放列表名称或简介不合法")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var owner string
	if err := s.db.QueryRow(`SELECT user_id FROM playlists WHERE id = ?`, p.ID).Scan(&owner); err != nil {
		return errNotFound
	}
	if owner != actorID {
		return errors.New("无权修改该播放列表")
	}
	_, err := s.db.Exec(`UPDATE playlists SET name = ?, description = ?, is_public = ?, updated_at = ? WHERE id = ?`,
		p.Name, p.Description, boolToInt(p.IsPublic), nowString(), p.ID)
	return err
}

func (s *Store) DeletePlaylist(id int64, actorID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var owner string
	if err := s.db.QueryRow(`SELECT user_id FROM playlists WHERE id = ?`, id).Scan(&owner); err != nil {
		return errNotFound
	}
	if owner != actorID {
		return errors.New("无权删除该播放列表")
	}
	if _, err := s.db.Exec(`DELETE FROM playlist_videos WHERE playlist_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM playlists WHERE id = ?`, id)
	return err
}

func (s *Store) AddVideoToPlaylist(playlistID int64, actorID, videoKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var owner string
	if err := s.db.QueryRow(`SELECT user_id FROM playlists WHERE id = ?`, playlistID).Scan(&owner); err != nil {
		return errNotFound
	}
	if owner != actorID {
		return errors.New("无权修改该播放列表")
	}
	idx := s.videoIndexLocked(videoKey)
	if idx < 0 {
		return errNotFound
	}
	filename := s.videos[idx].VideoFilename
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlist_videos WHERE playlist_id = ?`, playlistID).Scan(&count)
	if count >= 500 {
		return errors.New("单个播放列表最多包含 500 个视频")
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM playlist_videos WHERE playlist_id = ? AND video_id = ?`, playlistID, filename).Scan(&exists)
	if exists > 0 {
		return nil
	}
	var maxPos int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(position), 0) FROM playlist_videos WHERE playlist_id = ?`, playlistID).Scan(&maxPos)
	now := nowString()
	if _, err := s.db.Exec(`INSERT INTO playlist_videos(playlist_id, video_id, position, added_at) VALUES(?, ?, ?, ?)`,
		playlistID, filename, maxPos+1, now); err != nil {
		return err
	}
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, now, playlistID)
	return nil
}

func (s *Store) RemoveVideoFromPlaylist(playlistID int64, actorID, videoKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var owner string
	if err := s.db.QueryRow(`SELECT user_id FROM playlists WHERE id = ?`, playlistID).Scan(&owner); err != nil {
		return errNotFound
	}
	if owner != actorID {
		return errors.New("无权修改该播放列表")
	}
	idx := s.videoIndexLocked(videoKey)
	filename := videoKey
	if idx >= 0 {
		filename = s.videos[idx].VideoFilename
	}
	res, err := s.db.Exec(`DELETE FROM playlist_videos WHERE playlist_id = ? AND video_id = ?`, playlistID, filename)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, nowString(), playlistID)
	return nil
}

func (s *Store) PlaylistVideos(playlistID int64) []Video {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playlistVideosLocked(playlistID)
}

func (s *Store) playlistVideosLocked(playlistID int64) []Video {
	rows, err := s.db.Query(`SELECT video_id FROM playlist_videos WHERE playlist_id = ? ORDER BY position, added_at, rowid`, playlistID)
	if err != nil {
		return []Video{}
	}
	defer rows.Close()
	out := []Video{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		idx := s.videoIndexLocked(id)
		if idx < 0 {
			continue
		}
		out = append(out, s.videos[idx].Copy())
	}
	return out
}

func findComment(list []Comment, id string) (Comment, bool) {
	for _, c := range list {
		if formatInt64(int64(c.ID)) == id {
			return c, true
		}
	}
	return Comment{}, false
}

// RelatedVideos returns up to limit other videos ranked by shared category
// and uploader, then popularity.
func (s *Store) RelatedVideos(videoKey string, limit int) []Video {
	if limit <= 0 {
		limit = 8
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx := s.videoIndexLocked(videoKey)
	if idx < 0 {
		return []Video{}
	}
	base := s.videos[idx]
	type scored struct {
		v     Video
		score int
	}
	candidates := make([]scored, 0, len(s.videos))
	for i := range s.videos {
		v := s.videos[i]
		if v.VideoFilename == base.VideoFilename {
			continue
		}
		score := 0
		if v.Category != "" && v.Category == base.Category {
			score += 3
		}
		if v.UserID != "" && v.UserID == base.UserID {
			score += 4
		}
		if v.Uploader != "" && v.Uploader == base.Uploader {
			score += 2
		}
		score += v.PlayCount / 100
		candidates = append(candidates, scored{v: v.Copy(), score: score})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].v.PlayCount > candidates[j].v.PlayCount
	})
	out := make([]Video, 0, minInt(limit, len(candidates)))
	for _, item := range candidates {
		if len(out) >= limit {
			break
		}
		out = append(out, item.v)
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func formatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
