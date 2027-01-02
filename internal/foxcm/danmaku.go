package foxcm

import (
	"errors"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxDanmakuLength    = 80
	DefaultDanmakuColor = "#ffffff"
	DefaultDanmakuMode  = "scroll"
)

var (
	errInvalidDanmakuContent = errors.New("弹幕不能为空且不能超过 80 个字符")
	errInvalidDanmakuColor   = errors.New("不支持的弹幕颜色")
	errInvalidDanmakuMode    = errors.New("不支持的弹幕显示方式")
	errDanmakuForbidden      = errors.New("只能删除自己的弹幕")
)

var allowedDanmakuColors = map[string]bool{
	"#ffffff": true,
	"#ffd166": true,
	"#ff7a85": true,
	"#4ecdc4": true,
	"#a78bfa": true,
	"#7dd3fc": true,
}

func normalizeDanmakuColor(color string) (string, bool) {
	color = strings.ToLower(strings.TrimSpace(color))
	if color == "" {
		return DefaultDanmakuColor, true
	}
	return color, allowedDanmakuColors[color]
}

func normalizeDanmakuMode(mode string) (string, bool) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return DefaultDanmakuMode, true
	}
	if mode != "scroll" && mode != "top" {
		return mode, false
	}
	return mode, true
}

// DanmakuForVideo returns the canonical video's timeline comments sorted by
// video time. afterID enables lightweight polling for newly sent comments.
func (s *Store) DanmakuForVideo(filename string, afterID int64) ([]Danmaku, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return nil, errNotFound
	}
	list := s.danmaku[s.videos[idx].VideoFilename]
	out := make([]Danmaku, 0, len(list))
	for _, item := range list {
		if afterID <= 0 || item.ID > afterID {
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TimeSec == out[j].TimeSec {
			return out[i].ID < out[j].ID
		}
		return out[i].TimeSec < out[j].TimeSec
	})
	return out, nil
}

func (s *Store) AddDanmaku(filename string, user User, content, color, mode string, timeSec float64) (Danmaku, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return Danmaku{}, errNotFound
	}
	content = strings.TrimSpace(content)
	if content == "" || utf8.RuneCountInString(content) > MaxDanmakuLength {
		return Danmaku{}, errInvalidDanmakuContent
	}
	color, ok := normalizeDanmakuColor(color)
	if !ok {
		return Danmaku{}, errInvalidDanmakuColor
	}
	mode, ok = normalizeDanmakuMode(mode)
	if !ok {
		return Danmaku{}, errInvalidDanmakuMode
	}
	if math.IsNaN(timeSec) || math.IsInf(timeSec, 0) || timeSec < 0 {
		timeSec = 0
	}
	if timeSec > 86400 {
		timeSec = 86400
	}
	videoFilename := s.videos[idx].VideoFilename
	s.danmakuSeq++
	item := Danmaku{
		ID:        s.danmakuSeq,
		VideoID:   videoFilename,
		UserID:    user.ID,
		Username:  user.Username,
		Content:   content,
		Color:     color,
		Mode:      mode,
		TimeSec:   timeSec,
		CreatedAt: nowString(),
	}
	oldList := s.danmaku[videoFilename]
	s.danmaku[videoFilename] = append(oldList, item)
	if err := s.saveDanmakuLocked(); err != nil {
		// Keep memory consistent with the database when persistence fails.
		s.danmaku[videoFilename] = oldList
		return Danmaku{}, err
	}
	s.syncDanmakuTopicsLocked(videoFilename, item, user)
	return item, nil
}

// withoutDanmakuAt returns a copy of list without the element at index i. The
// copy keeps the caller's rollback snapshot intact (append on the original
// slice would overwrite the removed element in place).
func withoutDanmakuAt(list []Danmaku, i int) []Danmaku {
	out := make([]Danmaku, 0, len(list)-1)
	out = append(out, list[:i]...)
	out = append(out, list[i+1:]...)
	return out
}

func (s *Store) DeleteDanmaku(filename string, id int64, actor User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.videoIndexLocked(filename)
	if idx < 0 {
		return errNotFound
	}
	video := s.videos[idx]
	videoFilename := video.VideoFilename
	list := s.danmaku[videoFilename]
	found := -1
	for i := range list {
		if list[i].ID == id {
			found = i
			break
		}
	}
	if found < 0 {
		return errNotFound
	}
	item := list[found]
	if item.UserID != actor.ID && video.UserID != actor.ID && !actor.IsAdmin {
		return errDanmakuForbidden
	}
	remaining := withoutDanmakuAt(list, found)
	if len(remaining) == 0 {
		delete(s.danmaku, videoFilename)
	} else {
		s.danmaku[videoFilename] = remaining
	}
	if err := s.saveDanmakuLocked(); err != nil {
		s.danmaku[videoFilename] = list
		return err
	}
	if s.db != nil {
		_, _ = s.db.Exec(`DELETE FROM reports WHERE target_type = 'danmaku' AND target_id = ?`, formatInt64(id))
		_, _ = s.db.Exec(`DELETE FROM topic_links WHERE target_type = 'danmaku' AND target_id = ?`, formatInt64(id))
	}
	return nil
}

// DanmakuVideoKey returns the video filename that owns a global danmaku id.
// It is used to broadcast admin deletions to viewers of that video.
func (s *Store) DanmakuVideoKey(id int64) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for filename, list := range s.danmaku {
		for _, item := range list {
			if item.ID == id {
				return filename, true
			}
		}
	}
	return "", false
}

// DeleteDanmakuByID removes a danmaku by its global id (admin moderation does
// not need to know which video it belongs to).
func (s *Store) DeleteDanmakuByID(id int64, actor User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for filename, list := range s.danmaku {
		for i := range list {
			if list[i].ID != id {
				continue
			}
			if !actor.IsAdmin {
				return errDanmakuForbidden
			}
			remaining := withoutDanmakuAt(list, i)
			if len(remaining) == 0 {
				delete(s.danmaku, filename)
			} else {
				s.danmaku[filename] = remaining
			}
			if err := s.saveDanmakuLocked(); err != nil {
				s.danmaku[filename] = list
				return err
			}
			if s.db != nil {
				_, _ = s.db.Exec(`DELETE FROM reports WHERE target_type = 'danmaku' AND target_id = ?`, formatInt64(id))
				_, _ = s.db.Exec(`DELETE FROM topic_links WHERE target_type = 'danmaku' AND target_id = ?`, formatInt64(id))
			}
			return nil
		}
	}
	return errNotFound
}

// AdminDanmakuPage returns danmaku for moderation, optionally filtered by a
// case-insensitive substring of the content, username or video id.
func (s *Store) AdminDanmakuPage(query string, page, pageSize int) ([]Danmaku, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	out := []Danmaku{}
	for filename, list := range s.danmaku {
		for _, item := range list {
			if q != "" {
				hay := strings.ToLower(item.Content + " " + item.Username + " " + filename + " " + item.VideoID)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			if item.VideoID == "" {
				item.VideoID = filename
			}
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	page, pageSize = normalizePage(page, pageSize)
	total := len(out)
	start, end := pageBounds(total, page, pageSize)
	return out[start:end], total
}
