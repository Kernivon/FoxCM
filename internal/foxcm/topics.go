package foxcm

import (
	"database/sql"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	// MaxTopicNameRunes limits a topic name so URLs and cards stay readable.
	MaxTopicNameRunes   = 24
	maxTopicsPerContent = 10
)

var errInvalidTopicName = errors.New("话题名称只能包含中文、字母、数字、下划线和短横线，长度 1-24 个字符")

// Topic is a user-creatable hashtag. Topics are created automatically the
// first time someone writes #name in a video's metadata, a comment or a
// danmaku, or explicitly through the topics page.
type Topic struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	CreatedBy     string `json:"created_by"`
	CreatedByName string `json:"created_by_name"`
	CreatedAt     string `json:"created_at"`
	VideoCount    int    `json:"video_count"`
	CommentCount  int    `json:"comment_count"`
	DanmakuCount  int    `json:"danmaku_count"`
	UsageCount    int    `json:"usage_count"`
}

// TopicMention is a comment or danmaku that references a topic.
type TopicMention struct {
	Kind          string `json:"kind"`
	TargetID      string `json:"target_id"`
	VideoFilename string `json:"video_filename"`
	VideoID       string `json:"video_id"`
	VideoTitle    string `json:"video_title"`
	Username      string `json:"username"`
	Text          string `json:"text"`
	Time          string `json:"time"`
}

func topicNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

// normalizeTopicInput accepts a raw user/topic string such as "#周末补番" and
// returns the canonical display name and case-insensitive lookup key.
func normalizeTopicInput(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimLeft(raw, "#＃")
	raw = strings.TrimSpace(raw)
	runes := []rune(raw)
	if len(runes) == 0 || len(runes) > MaxTopicNameRunes {
		return "", "", false
	}
	for _, r := range runes {
		if !topicNameRune(r) {
			return "", "", false
		}
	}
	name := string(runes)
	return name, strings.ToLower(name), true
}

// ExtractTopicNames finds #话题 occurrences in free text, skipping duplicates
// and topics longer than MaxTopicNameRunes. # and full-width ＃ are both
// recognised so Chinese input methods work naturally.
func ExtractTopicNames(text string) []string {
	runes := []rune(text)
	out := make([]string, 0, 2)
	seen := map[string]bool{}
	for i := 0; i < len(runes); {
		if runes[i] != '#' && runes[i] != '＃' {
			i++
			continue
		}
		j := i + 1
		for j < len(runes) && topicNameRune(runes[j]) {
			j++
		}
		if j == i+1 {
			i++
			continue
		}
		name, key, ok := normalizeTopicInput(string(runes[i+1 : j]))
		if ok && !seen[key] {
			seen[key] = true
			out = append(out, name)
			if len(out) >= maxTopicsPerContent {
				break
			}
		}
		i = j
	}
	return out
}

const topicSelectSQL = `SELECT t.id, t.name, t.created_by, t.created_by_name, t.created_at,
	COALESCE(SUM(CASE WHEN l.target_type = 'video' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN l.target_type = 'comment' THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN l.target_type = 'danmaku' THEN 1 ELSE 0 END), 0)
	FROM topics t LEFT JOIN topic_links l ON l.topic_id = t.id`

func scanTopic(scanner interface{ Scan(...any) error }) (Topic, error) {
	var t Topic
	err := scanner.Scan(&t.ID, &t.Name, &t.CreatedBy, &t.CreatedByName, &t.CreatedAt,
		&t.VideoCount, &t.CommentCount, &t.DanmakuCount)
	t.UsageCount = t.VideoCount + t.CommentCount + t.DanmakuCount
	return t, err
}

// ensureTopicsLocked creates any missing topics for names and returns their
// ids. The caller must hold s.mu for writing.
func (s *Store) ensureTopicsLocked(names []string, actor User) ([]int64, error) {
	if s.db == nil {
		return nil, errors.New("数据库尚未初始化")
	}
	ids := make([]int64, 0, len(names))
	now := nowString()
	seen := map[string]bool{}
	for _, raw := range names {
		name, key, ok := normalizeTopicInput(raw)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO topics(name, name_key, created_by, created_by_name, created_at) VALUES(?, ?, ?, ?, ?)`,
			name, key, actor.ID, actor.Username, now); err != nil {
			return nil, err
		}
		var id int64
		if err := s.db.QueryRow(`SELECT id FROM topics WHERE name_key = ?`, key).Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// replaceTopicLinksLocked replaces all topic associations for one target
// (video metadata, a comment or a danmaku) with those found in text.
// The caller must hold s.mu for writing.
func (s *Store) replaceTopicLinksLocked(targetType, videoFilename, targetID string, names []string, actor User) error {
	if s.db == nil {
		return nil
	}
	ids, err := s.ensureTopicsLocked(names, actor)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM topic_links WHERE target_type = ? AND video_filename = ? AND target_id = ?`,
		targetType, videoFilename, targetID); err != nil {
		return err
	}
	createdAt := nowString()
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO topic_links(topic_id, target_type, video_filename, target_id, created_at) VALUES(?, ?, ?, ?, ?)`,
			id, targetType, videoFilename, targetID, createdAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// syncVideoTopicsLocked keeps a video's topic links in sync with the hashtags
// in its title and description. The caller must hold s.mu for writing.
func (s *Store) syncVideoTopicsLocked(v Video) error {
	names := ExtractTopicNames(v.Title + " " + v.Description)
	return s.replaceTopicLinksLocked("video", v.VideoFilename, "", names, User{ID: v.UserID, Username: v.Uploader})
}

// syncCommentTopicsLocked associates hashtags in a comment with topics.
func (s *Store) syncCommentTopicsLocked(filename string, comment Comment, actor User) {
	if err := s.replaceTopicLinksLocked("comment", filename, strconv.Itoa(comment.ID), ExtractTopicNames(comment.Text), actor); err != nil {
		log.Printf("同步评论话题失败: %v", err)
	}
}

// syncDanmakuTopicsLocked associates hashtags in a danmaku with topics.
func (s *Store) syncDanmakuTopicsLocked(filename string, item Danmaku, actor User) {
	if err := s.replaceTopicLinksLocked("danmaku", filename, strconv.FormatInt(item.ID, 10), ExtractTopicNames(item.Content), actor); err != nil {
		log.Printf("同步弹幕话题失败: %v", err)
	}
}

// backfillTopicsLocked scans existing content once after upgrading so hashtags
// that were already written before this feature existed are indexed too.
// The caller must hold s.mu for writing.
func (s *Store) backfillTopicsLocked() {
	if s.db == nil {
		return
	}
	var marker string
	err := s.db.QueryRow(`SELECT value FROM app_meta WHERE key = 'topics_backfilled_v1'`).Scan(&marker)
	if err == nil {
		return
	}
	if err != sql.ErrNoRows {
		log.Printf("检查话题索引标记失败: %v", err)
		return
	}
	for _, v := range s.videos {
		if err := s.syncVideoTopicsLocked(v); err != nil {
			log.Printf("回填视频话题失败: %v", err)
			return
		}
	}
	for filename, list := range s.comments {
		for _, c := range list {
			actor := User{ID: c.UserID, Username: c.Username}
			if err := s.replaceTopicLinksLocked("comment", filename, strconv.Itoa(c.ID), ExtractTopicNames(c.Text), actor); err != nil {
				log.Printf("回填评论话题失败: %v", err)
				return
			}
		}
	}
	for filename, list := range s.danmaku {
		for _, item := range list {
			actor := User{ID: item.UserID, Username: item.Username}
			if err := s.replaceTopicLinksLocked("danmaku", filename, strconv.FormatInt(item.ID, 10), ExtractTopicNames(item.Content), actor); err != nil {
				log.Printf("回填弹幕话题失败: %v", err)
				return
			}
		}
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO app_meta(key, value) VALUES('topics_backfilled_v1', ?)`, nowString()); err != nil {
		log.Printf("保存话题索引标记失败: %v", err)
	}
}

func (s *Store) topicByNameLocked(key string) (Topic, bool, error) {
	row := s.db.QueryRow(topicSelectSQL+` WHERE t.name_key = ? GROUP BY t.id`, key)
	t, err := scanTopic(row)
	if err == sql.ErrNoRows {
		return Topic{}, false, nil
	}
	if err != nil {
		return Topic{}, false, err
	}
	return t, true, nil
}

// Topics lists topics ordered by usage, optionally filtered by a
// case-insensitive substring of the topic name.
func (s *Store) Topics(query string) []Topic {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Topic{}
	if s.db == nil {
		return out
	}
	q := strings.ToLower(strings.TrimSpace(query))
	q = strings.TrimLeft(q, "#＃")
	sqlText := topicSelectSQL
	args := []any{}
	if q != "" {
		sqlText += ` WHERE instr(t.name_key, ?) > 0`
		args = append(args, q)
	}
	sqlText += ` GROUP BY t.id ORDER BY COUNT(l.topic_id) DESC, t.name COLLATE NOCASE ASC`
	rows, err := s.db.Query(sqlText, args...)
	if err != nil {
		log.Printf("查询话题列表失败: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTopic(rows)
		if err != nil {
			log.Printf("读取话题失败: %v", err)
			return out
		}
		out = append(out, t)
	}
	return out
}

// TopicByName returns a topic by its display name (case-insensitive).
func (s *Store) TopicByName(name string) (Topic, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return Topic{}, false
	}
	_, key, ok := normalizeTopicInput(name)
	if !ok {
		return Topic{}, false
	}
	t, found, err := s.topicByNameLocked(key)
	if err != nil {
		log.Printf("查询话题失败: %v", err)
		return Topic{}, false
	}
	return t, found
}

// TopicsForVideo returns the topics currently linked to a video.
func (s *Store) TopicsForVideo(videoFilename string) []Topic {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Topic{}
	if s.db == nil {
		return out
	}
	rows, err := s.db.Query(`SELECT t.id, t.name FROM topic_links l JOIN topics t ON t.id = l.topic_id
		WHERE l.target_type = 'video' AND l.video_filename = ? ORDER BY t.name COLLATE NOCASE ASC`, videoFilename)
	if err != nil {
		log.Printf("查询视频话题失败: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var t Topic
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			continue
		}
		out = append(out, t)
	}
	return out
}

// CreateTopic explicitly creates a topic or returns the existing one. The
// second return value reports whether the topic already existed.
func (s *Store) CreateTopic(raw string, actor User) (Topic, bool, error) {
	name, key, ok := normalizeTopicInput(raw)
	if !ok {
		return Topic{}, false, errInvalidTopicName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return Topic{}, false, errors.New("数据库尚未初始化")
	}
	existing, found, err := s.topicByNameLocked(key)
	if err != nil {
		return Topic{}, false, err
	}
	if found {
		return existing, true, nil
	}
	now := nowString()
	res, err := s.db.Exec(`INSERT INTO topics(name, name_key, created_by, created_by_name, created_at) VALUES(?, ?, ?, ?, ?)`,
		name, key, actor.ID, actor.Username, now)
	if err != nil {
		return Topic{}, false, err
	}
	id, _ := res.LastInsertId()
	return Topic{ID: id, Name: name, CreatedBy: actor.ID, CreatedByName: actor.Username, CreatedAt: now}, false, nil
}

// TopicDetail returns a topic, the videos tagged with it and recent comments
// or danmaku referencing it.
func (s *Store) TopicDetail(name string) (Topic, []Video, []TopicMention, bool) {
	_, key, ok := normalizeTopicInput(name)
	if !ok {
		return Topic{}, nil, nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return Topic{}, nil, nil, false
	}
	topic, found, err := s.topicByNameLocked(key)
	if err != nil || !found {
		return Topic{}, nil, nil, false
	}
	videos := []Video{}
	mentions := []TopicMention{}
	rows, err := s.db.Query(`SELECT target_type, video_filename, target_id FROM topic_links
		WHERE topic_id = ? ORDER BY created_at DESC, rowid DESC`, topic.ID)
	if err != nil {
		log.Printf("查询话题内容失败: %v", err)
		return topic, videos, mentions, true
	}
	type rawLink struct{ kind, filename, targetID string }
	links := []rawLink{}
	for rows.Next() {
		var l rawLink
		if err := rows.Scan(&l.kind, &l.filename, &l.targetID); err != nil {
			continue
		}
		links = append(links, l)
	}
	rows.Close()
	videoIndex := map[string]Video{}
	for _, v := range s.videos {
		videoIndex[v.VideoFilename] = v
	}
	for _, l := range links {
		v, hasVideo := videoIndex[l.filename]
		videoID, videoTitle := l.filename, ""
		if hasVideo {
			videoID = v.PublicID()
			videoTitle = v.Title
		}
		switch l.kind {
		case "video":
			if hasVideo {
				videos = append(videos, v.Copy())
			}
		case "comment":
			id, err := strconv.Atoi(l.targetID)
			if err != nil {
				continue
			}
			for _, c := range s.comments[l.filename] {
				if c.ID == id {
					mentions = append(mentions, TopicMention{
						Kind: "comment", TargetID: l.targetID, VideoFilename: l.filename, VideoID: videoID,
						VideoTitle: videoTitle, Username: c.Username, Text: c.Text, Time: c.CreatedAt,
					})
					break
				}
			}
		case "danmaku":
			id, err := strconv.ParseInt(l.targetID, 10, 64)
			if err != nil {
				continue
			}
			for _, d := range s.danmaku[l.filename] {
				if d.ID == id {
					mentions = append(mentions, TopicMention{
						Kind: "danmaku", TargetID: l.targetID, VideoFilename: l.filename, VideoID: videoID,
						VideoTitle: videoTitle, Username: d.Username, Text: d.Content, Time: d.CreatedAt,
					})
					break
				}
			}
		}
	}
	sort.SliceStable(videos, func(i, j int) bool {
		return parseTime(videos[i].CreatedAt).After(parseTime(videos[j].CreatedAt))
	})
	sort.SliceStable(mentions, func(i, j int) bool { return mentions[i].Time > mentions[j].Time })
	if len(mentions) > 100 {
		mentions = mentions[:100]
	}
	return topic, videos, mentions, true
}
