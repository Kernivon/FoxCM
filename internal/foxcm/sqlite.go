package foxcm

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	_ "modernc.org/sqlite"
)

const sqliteDatabaseFile = "foxcm.db"

var sqliteSchema = []string{
	`CREATE TABLE IF NOT EXISTS app_meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS users (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL,
		email TEXT NOT NULL DEFAULT '',
		is_admin INTEGER NOT NULL DEFAULT 0,
		avatar_filename TEXT NOT NULL DEFAULT '',
		avatar_url TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		last_login TEXT NOT NULL DEFAULT '',
		coins INTEGER NOT NULL DEFAULT 0,
		last_checkin_date TEXT NOT NULL DEFAULT '',
		checkin_streak INTEGER NOT NULL DEFAULT 0,
		player_prefs TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS videos (
		fcv_id TEXT PRIMARY KEY,
		uuid TEXT NOT NULL DEFAULT '',
		video_filename TEXT NOT NULL UNIQUE,
		cover_filename TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		uploader TEXT NOT NULL DEFAULT '',
		upload_time TEXT NOT NULL DEFAULT '',
		user_id TEXT NOT NULL DEFAULT '',
		play_count INTEGER NOT NULL DEFAULT 0,
		like_count INTEGER NOT NULL DEFAULT 0,
		favorite_count INTEGER NOT NULL DEFAULT 0,
		comment_count INTEGER NOT NULL DEFAULT 0,
		views_per_day INTEGER NOT NULL DEFAULT 0,
		video_storage_type TEXT NOT NULL DEFAULT '',
		video_url TEXT NOT NULL DEFAULT '',
		cover_storage_type TEXT NOT NULL DEFAULT '',
		cover_url TEXT NOT NULL DEFAULT '',
		video_size INTEGER NOT NULL DEFAULT 0,
		cover_size INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT '',
		coin_count INTEGER NOT NULL DEFAULT 0,
		duration_sec REAL NOT NULL DEFAULT 0,
		width INTEGER NOT NULL DEFAULT 0,
		height INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS video_likes (
		video_filename TEXT NOT NULL,
		user_id TEXT NOT NULL,
		PRIMARY KEY (video_filename, user_id)
	)`,
	`CREATE TABLE IF NOT EXISTS video_favorites (
		video_filename TEXT NOT NULL,
		user_id TEXT NOT NULL,
		PRIMARY KEY (video_filename, user_id)
	)`,
	`CREATE TABLE IF NOT EXISTS video_tips (
		video_filename TEXT NOT NULL,
		user_id TEXT NOT NULL,
		PRIMARY KEY (video_filename, user_id)
	)`,
	`CREATE TABLE IF NOT EXISTS comments (
		video_filename TEXT NOT NULL,
		id INTEGER NOT NULL,
		user_id TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		comment_text TEXT NOT NULL DEFAULT '',
		comment_time TEXT NOT NULL DEFAULT '',
		likes INTEGER NOT NULL DEFAULT 0,
		parent_id INTEGER NOT NULL DEFAULT 0,
		reply_to TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (video_filename, id)
	)`,
	`CREATE TABLE IF NOT EXISTS comment_likes (
		video_filename TEXT NOT NULL,
		comment_id INTEGER NOT NULL,
		user_id TEXT NOT NULL,
		PRIMARY KEY (video_filename, comment_id, user_id)
	)`,
	`CREATE TABLE IF NOT EXISTS system_config (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		title TEXT NOT NULL,
		webdav_enabled INTEGER NOT NULL DEFAULT 0,
		webdav_url TEXT NOT NULL DEFAULT '',
		webdav_username TEXT NOT NULL DEFAULT '',
		webdav_password TEXT NOT NULL DEFAULT '',
		webdav_root TEXT NOT NULL DEFAULT '',
		webdav_public_url TEXT NOT NULL DEFAULT '',
		cloudreve_enabled INTEGER NOT NULL DEFAULT 0,
		cloudreve_base_url TEXT NOT NULL DEFAULT '',
		cloudreve_email TEXT NOT NULL DEFAULT '',
		cloudreve_password TEXT NOT NULL DEFAULT '',
		cloudreve_root TEXT NOT NULL DEFAULT '',
		cloudreve_chunk_size_mb INTEGER NOT NULL DEFAULT 0,
		checkin_min INTEGER NOT NULL DEFAULT 1,
		checkin_max INTEGER NOT NULL DEFAULT 5,
		tip_cost INTEGER NOT NULL DEFAULT 1,
		moderation_words TEXT NOT NULL DEFAULT '',
		max_duration_sec INTEGER NOT NULL DEFAULT 14400,
		max_width INTEGER NOT NULL DEFAULT 7680,
		max_height INTEGER NOT NULL DEFAULT 4320
	)`,
	`CREATE TABLE IF NOT EXISTS coin_transactions (
		id INTEGER PRIMARY KEY,
		user_id TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT '',
		amount INTEGER NOT NULL DEFAULT 0,
		balance INTEGER NOT NULL DEFAULT 0,
		note TEXT NOT NULL DEFAULT '',
		related_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS danmaku (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		video_filename TEXT NOT NULL,
		user_id TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		color TEXT NOT NULL DEFAULT '#ffffff',
		mode TEXT NOT NULL DEFAULT 'scroll',
		time_sec REAL NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_danmaku_video_time ON danmaku(video_filename, time_sec, id)`,
	`CREATE INDEX IF NOT EXISTS idx_comments_video ON comments(video_filename)`,
	`CREATE INDEX IF NOT EXISTS idx_coin_transactions_user ON coin_transactions(user_id, id)`,
	`CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL DEFAULT '',
		csrf_token TEXT NOT NULL DEFAULT '',
		access_token TEXT NOT NULL DEFAULT '',
		refresh_token TEXT NOT NULL DEFAULT '',
		pending_2fa TEXT NOT NULL DEFAULT '',
		oauth_state TEXT NOT NULL DEFAULT '',
		oauth_verifier TEXT NOT NULL DEFAULT '',
		oauth_next TEXT NOT NULL DEFAULT '',
		oauth_expires INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS session_flashes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL,
		kind TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS idx_session_flashes_session ON session_flashes(session_id, id)`,
	`CREATE TABLE IF NOT EXISTS login_attempts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		key TEXT NOT NULL,
		attempted_at INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_login_attempts_key ON login_attempts(key, attempted_at)`,
	`CREATE TABLE IF NOT EXISTS reports (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		target_type TEXT NOT NULL DEFAULT '',
		video_id TEXT NOT NULL DEFAULT '',
		target_id TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '',
		reporter_id TEXT NOT NULL DEFAULT '',
		reporter_name TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'pending',
		handler_id TEXT NOT NULL DEFAULT '',
		handler_name TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		handled_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_reports_status ON reports(status, id)`,
	`CREATE TABLE IF NOT EXISTS notifications (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		kind TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		link TEXT NOT NULL DEFAULT '',
		from_user_id TEXT NOT NULL DEFAULT '',
		from_username TEXT NOT NULL DEFAULT '',
		is_read INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, id)`,
	`CREATE TABLE IF NOT EXISTS watch_history (
		user_id TEXT NOT NULL,
		video_id TEXT NOT NULL,
		position_sec REAL NOT NULL DEFAULT 0,
		duration_sec REAL NOT NULL DEFAULT 0,
		updated_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, video_id)
	)`,
	`CREATE TABLE IF NOT EXISTS playlists (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		is_public INTEGER NOT NULL DEFAULT 1,
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS playlist_videos (
		playlist_id INTEGER NOT NULL,
		video_id TEXT NOT NULL,
		position INTEGER NOT NULL DEFAULT 0,
		added_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (playlist_id, video_id)
	)`,
	`CREATE TABLE IF NOT EXISTS topics (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		name_key TEXT NOT NULL UNIQUE,
		created_by TEXT NOT NULL DEFAULT '',
		created_by_name TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS topic_links (
		topic_id INTEGER NOT NULL,
		target_type TEXT NOT NULL,
		video_filename TEXT NOT NULL,
		target_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (topic_id, target_type, video_filename, target_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_topic_links_video ON topic_links(video_filename)`,
	`CREATE INDEX IF NOT EXISTS idx_topic_links_target ON topic_links(target_type, video_filename, target_id)`,
}

func (s *Store) ensureDatabaseLocked() error {
	if s.db != nil {
		return nil
	}
	if err := os.MkdirAll(s.dataDir, 0755); err != nil {
		return err
	}
	path := filepath.Join(s.dataDir, sqliteDatabaseFile)
	// Connection-level PRAGMAs travel in the DSN so every pooled connection
	// starts with them, not only the first one.
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}
	// Writes are serialised by the store mutex; a small pool keeps concurrent
	// read-only queries (search, admin pages) from queueing behind them.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	for _, pragma := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return fmt.Errorf("初始化 SQLite 失败: %w", err)
		}
	}
	for _, statement := range sqliteSchema {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			return fmt.Errorf("创建 SQLite 数据表失败: %w", err)
		}
	}
	// Bring databases created by earlier releases up to the current schema.
	for _, column := range []struct{ table, name, definition string }{
		{"videos", "duration_sec", "REAL NOT NULL DEFAULT 0"},
		{"videos", "width", "INTEGER NOT NULL DEFAULT 0"},
		{"videos", "height", "INTEGER NOT NULL DEFAULT 0"},
		{"comments", "parent_id", "INTEGER NOT NULL DEFAULT 0"},
		{"comments", "reply_to", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "moderation_words", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "max_duration_sec", "INTEGER NOT NULL DEFAULT 14400"},
		{"system_config", "max_width", "INTEGER NOT NULL DEFAULT 7680"},
		{"system_config", "max_height", "INTEGER NOT NULL DEFAULT 4320"},
		{"system_config", "cloudreve_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"system_config", "cloudreve_base_url", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "cloudreve_email", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "cloudreve_password", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "cloudreve_root", "TEXT NOT NULL DEFAULT ''"},
		{"system_config", "cloudreve_chunk_size_mb", "INTEGER NOT NULL DEFAULT 0"},
		{"users", "player_prefs", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureSQLiteColumn(db, column.table, column.name, column.definition); err != nil {
			_ = db.Close()
			return fmt.Errorf("升级 SQLite 数据表失败: %w", err)
		}
	}
	// FTS5 is optional: when the SQLite build lacks it, search falls back to LIKE.
	if _, err := db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS videos_fts USING fts5(
		title, description, uploader, category, fcv_id, uuid, video_filename,
		tokenize='unicode61'
	)`); err != nil {
		log.Printf("警告: SQLite FTS5 不可用，搜索将回退到 LIKE: %v", err)
	}
	_ = os.Chmod(path, 0600)
	s.db = db
	return nil
}

func ensureSQLiteColumn(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if found {
		return nil
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + definition)
	return err
}

func (s *Store) databaseInitializedLocked() (bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM app_meta WHERE key = 'data_initialized'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return value == "1", nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *Store) saveWithTransactionLocked(fn func(*sql.Tx) error) error {
	if err := s.ensureDatabaseLocked(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO app_meta(key, value) VALUES('data_initialized', '1')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) saveAllLocked() error {
	return s.saveWithTransactionLocked(func(tx *sql.Tx) error {
		if err := s.writeUsersLocked(tx); err != nil {
			return err
		}
		if err := s.writeVideosLocked(tx); err != nil {
			return err
		}
		if err := s.writeCommentsLocked(tx); err != nil {
			return err
		}
		if err := s.writeCoinTransactionsLocked(tx); err != nil {
			return err
		}
		if err := s.writeConfigLocked(tx); err != nil {
			return err
		}
		return s.writeDanmakuLocked(tx)
	})
}

func (s *Store) saveUsersLocked() error {
	return s.saveWithTransactionLocked(s.writeUsersLocked)
}

func (s *Store) saveVideosLocked() error {
	return s.saveWithTransactionLocked(s.writeVideosLocked)
}

// saveVideoLocked persists a single video row together with its like,
// favourite, tip and search-index rows. Hot counters (plays, likes) use it so
// they no longer rewrite every video in the library.
func (s *Store) saveVideoLocked(v Video) error {
	return s.saveWithTransactionLocked(func(tx *sql.Tx) error {
		return s.upsertVideoTx(tx, v)
	})
}

func (s *Store) saveCommentsLocked() error {
	return s.saveWithTransactionLocked(s.writeCommentsLocked)
}

func (s *Store) saveConfigLocked() error {
	return s.saveWithTransactionLocked(s.writeConfigLocked)
}

func (s *Store) saveCoinTransactionsLocked() error {
	return s.saveWithTransactionLocked(s.writeCoinTransactionsLocked)
}

func (s *Store) saveDanmakuLocked() error {
	return s.saveWithTransactionLocked(s.writeDanmakuLocked)
}

func (s *Store) writeUsersLocked(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM users`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO users(
		id, username, email, is_admin, avatar_filename, avatar_url,
		created_at, last_login, coins, last_checkin_date, checkin_streak, player_prefs
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, u := range s.users {
		if _, err := stmt.Exec(u.ID, u.Username, u.Email, boolToInt(u.IsAdmin), u.AvatarFile,
			u.AvatarURL, u.CreatedAt, u.LastLogin, u.Coins, u.LastCheckInDate, u.CheckInStreak, u.PlayerPrefs); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) writeVideosLocked(tx *sql.Tx) error {
	if s.videos == nil {
		s.videos = []Video{}
	}
	rows, err := tx.Query(`SELECT video_filename FROM videos`)
	if err != nil {
		return err
	}
	stale := []string{}
	for rows.Next() {
		var filename string
		if err := rows.Scan(&filename); err != nil {
			rows.Close()
			return err
		}
		stale = append(stale, filename)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	keep := make(map[string]bool, len(s.videos))
	for i := range s.videos {
		keep[s.videos[i].VideoFilename] = true
	}
	// Rows removed from memory (deleted videos) are dropped before the upserts.
	for _, filename := range stale {
		if keep[filename] {
			continue
		}
		if err := deleteVideoTx(tx, filename); err != nil {
			return err
		}
	}
	for i := range s.videos {
		if err := s.upsertVideoTx(tx, s.videos[i]); err != nil {
			return err
		}
	}
	return nil
}

// upsertVideoTx writes exactly one video: its row, its per-user like /
// favourite / tip rows and its search index entry.
func (s *Store) upsertVideoTx(tx *sql.Tx, v Video) error {
	// A re-keyed video keeps its media filename, so remove the stale row first
	// to stay inside the unique index on video_filename.
	if _, err := tx.Exec(`DELETE FROM videos WHERE video_filename = ? AND fcv_id <> ?`,
		v.VideoFilename, v.FCVID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO videos(
		fcv_id, uuid, video_filename, cover_filename, title, description, uploader,
		upload_time, user_id, play_count, like_count, favorite_count, comment_count,
		views_per_day, video_storage_type, video_url, cover_storage_type, cover_url,
		video_size, cover_size, created_at, updated_at, category, coin_count,
		duration_sec, width, height
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(fcv_id) DO UPDATE SET
		uuid = excluded.uuid,
		video_filename = excluded.video_filename,
		cover_filename = excluded.cover_filename,
		title = excluded.title,
		description = excluded.description,
		uploader = excluded.uploader,
		upload_time = excluded.upload_time,
		user_id = excluded.user_id,
		play_count = excluded.play_count,
		like_count = excluded.like_count,
		favorite_count = excluded.favorite_count,
		comment_count = excluded.comment_count,
		views_per_day = excluded.views_per_day,
		video_storage_type = excluded.video_storage_type,
		video_url = excluded.video_url,
		cover_storage_type = excluded.cover_storage_type,
		cover_url = excluded.cover_url,
		video_size = excluded.video_size,
		cover_size = excluded.cover_size,
		created_at = excluded.created_at,
		updated_at = excluded.updated_at,
		category = excluded.category,
		coin_count = excluded.coin_count,
		duration_sec = excluded.duration_sec,
		width = excluded.width,
		height = excluded.height`,
		v.FCVID, v.UUID, v.VideoFilename, v.CoverFilename, v.Title,
		v.Description, v.Uploader, v.UploadTime, v.UserID, v.PlayCount, v.LikeCount,
		v.FavoriteCount, v.CommentCount, v.ViewsPerDay, v.VideoStorageType, v.VideoURL,
		v.CoverStorageType, v.CoverURL, v.VideoSize, v.CoverSize, v.CreatedAt,
		v.UpdatedAt, v.Category, v.CoinCount, v.DurationSec, v.Width, v.Height); err != nil {
		return err
	}
	for _, table := range []string{"video_likes", "video_favorites", "video_tips"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE video_filename = ?`, v.VideoFilename); err != nil {
			return err
		}
	}
	for _, userID := range v.LikedBy {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO video_likes(video_filename, user_id) VALUES(?, ?)`,
			v.VideoFilename, userID); err != nil {
			return err
		}
	}
	for _, userID := range v.FavoritedBy {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO video_favorites(video_filename, user_id) VALUES(?, ?)`,
			v.VideoFilename, userID); err != nil {
			return err
		}
	}
	for _, userID := range v.TippedBy {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO video_tips(video_filename, user_id) VALUES(?, ?)`,
			v.VideoFilename, userID); err != nil {
			return err
		}
	}
	return writeVideoFTSTx(tx, v)
}

// deleteVideoTx drops a video row and every row that references it.
func deleteVideoTx(tx *sql.Tx, videoFilename string) error {
	for _, table := range []string{"video_likes", "video_favorites", "video_tips", "videos"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE video_filename = ?`, videoFilename); err != nil {
			return err
		}
	}
	_, _ = tx.Exec(`DELETE FROM videos_fts WHERE video_filename = ?`, videoFilename)
	return nil
}

// ftsSpacedText separates CJK characters so that the unicode61 tokenizer can
// index Chinese text without an external segmenter. ASCII words stay whole.
func ftsSpacedText(text string) string {
	var b strings.Builder
	for _, r := range text {
		if isCJK(r) {
			b.WriteByte(' ')
			b.WriteRune(r)
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isCJK(r rune) bool {
	return (r >= 0x2E80 && r <= 0x9FFF) || (r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0x3040 && r <= 0x30FF)
}

func ftsQueryString(query string) string {
	fields := strings.FieldsFunc(query, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || isCJK(r))
	})
	terms := make([]string, 0, len(fields)*2)
	for _, field := range fields {
		for _, r := range field {
			if isCJK(r) {
				terms = append(terms, `"`+string(r)+`"`)
			}
		}
		if !containsCJK(field) {
			terms = append(terms, `"`+strings.ReplaceAll(field, `"`, `""`)+`"*`)
			continue
		}
		// Mixed ASCII + CJK field: index ASCII chunks as prefix tokens too.
		chunk := strings.Builder{}
		flush := func() {
			if chunk.Len() > 0 {
				terms = append(terms, `"`+strings.ReplaceAll(chunk.String(), `"`, `""`)+`"*`)
				chunk.Reset()
			}
		}
		for _, r := range field {
			if isCJK(r) {
				flush()
			} else {
				chunk.WriteRune(r)
			}
		}
		flush()
	}
	return strings.Join(terms, " ")
}

func containsCJK(text string) bool {
	for _, r := range text {
		if isCJK(r) {
			return true
		}
	}
	return false
}

// writeVideoFTSTx refreshes the search index entry of a single video. FTS5 is
// optional, so failures are ignored and search falls back to LIKE.
func writeVideoFTSTx(tx *sql.Tx, v Video) error {
	if _, err := tx.Exec(`DELETE FROM videos_fts WHERE video_filename = ?`, v.VideoFilename); err != nil {
		return nil
	}
	_, _ = tx.Exec(`INSERT INTO videos_fts(
		title, description, uploader, category, fcv_id, uuid, video_filename
	) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		ftsSpacedText(v.Title), ftsSpacedText(v.Description), ftsSpacedText(v.Uploader),
		ftsSpacedText(v.Category), v.FCVID, v.UUID, v.VideoFilename)
	return nil
}

func (s *Store) writeCommentsLocked(tx *sql.Tx) error {
	for _, table := range []string{"comment_likes", "comments"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return err
		}
	}
	commentStmt, err := tx.Prepare(`INSERT INTO comments(
		video_filename, id, user_id, username, comment_text, comment_time, likes, parent_id, reply_to
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer commentStmt.Close()
	likeStmt, err := tx.Prepare(`INSERT OR IGNORE INTO comment_likes(video_filename, comment_id, user_id) VALUES(?, ?, ?)`)
	if err != nil {
		return err
	}
	defer likeStmt.Close()
	for filename, list := range s.comments {
		for _, c := range list {
			if _, err := commentStmt.Exec(filename, c.ID, c.UserID, c.Username, c.Text, c.CreatedAt, c.Likes, c.ParentID, c.ReplyTo); err != nil {
				return err
			}
			for _, userID := range c.LikedBy {
				if _, err := likeStmt.Exec(filename, c.ID, userID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Store) writeConfigLocked(tx *sql.Tx) error {
	dav := s.config.WebDAV
	cr := s.config.Cloudreve
	cr.Normalize()
	coins := s.config.Coins
	moderation := s.config.Moderation
	moderation.Normalize()
	_, err := tx.Exec(`INSERT INTO system_config(
		id, title, webdav_enabled, webdav_url, webdav_username, webdav_password,
		webdav_root, webdav_public_url, cloudreve_enabled, cloudreve_base_url,
		cloudreve_email, cloudreve_password, cloudreve_root, cloudreve_chunk_size_mb,
		checkin_min, checkin_max, tip_cost,
		moderation_words, max_duration_sec, max_width, max_height
	) VALUES(1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		title = excluded.title,
		webdav_enabled = excluded.webdav_enabled,
		webdav_url = excluded.webdav_url,
		webdav_username = excluded.webdav_username,
		webdav_password = excluded.webdav_password,
		webdav_root = excluded.webdav_root,
		webdav_public_url = excluded.webdav_public_url,
		cloudreve_enabled = excluded.cloudreve_enabled,
		cloudreve_base_url = excluded.cloudreve_base_url,
		cloudreve_email = excluded.cloudreve_email,
		cloudreve_password = excluded.cloudreve_password,
		cloudreve_root = excluded.cloudreve_root,
		cloudreve_chunk_size_mb = excluded.cloudreve_chunk_size_mb,
		checkin_min = excluded.checkin_min,
		checkin_max = excluded.checkin_max,
		tip_cost = excluded.tip_cost,
		moderation_words = excluded.moderation_words,
		max_duration_sec = excluded.max_duration_sec,
		max_width = excluded.max_width,
		max_height = excluded.max_height`,
		s.config.Title, boolToInt(dav.Enabled), dav.URL, dav.Username, dav.Password, dav.Root,
		dav.PublicURL, boolToInt(cr.Enabled), cr.BaseURL, cr.Email, cr.Password, cr.Root, cr.ChunkSizeMB,
		coins.CheckinMin, coins.CheckinMax, coins.TipCost,
		strings.Join(moderation.SensitiveWords, "\n"), moderation.MaxDurationSec, moderation.MaxWidth, moderation.MaxHeight)
	return err
}

func (s *Store) writeCoinTransactionsLocked(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM coin_transactions`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO coin_transactions(
		id, user_id, username, kind, amount, balance, note, related_id, created_at
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, entry := range s.coinTx {
		if _, err := stmt.Exec(entry.ID, entry.UserID, entry.Username, entry.Kind, entry.Amount,
			entry.Balance, entry.Note, entry.RelatedID, entry.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) writeDanmakuLocked(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM danmaku`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO danmaku(
		id, video_filename, user_id, username, content, color, mode, time_sec, created_at
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for filename, list := range s.danmaku {
		for _, item := range list {
			if _, err := stmt.Exec(item.ID, filename, item.UserID, item.Username, item.Content,
				item.Color, item.Mode, item.TimeSec, item.CreatedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) loadFromDatabaseLocked() error {
	if err := s.loadUsersFromDatabaseLocked(); err != nil {
		return err
	}
	if err := s.loadVideosFromDatabaseLocked(); err != nil {
		return err
	}
	if err := s.loadCommentsFromDatabaseLocked(); err != nil {
		return err
	}
	if err := s.loadConfigFromDatabaseLocked(); err != nil {
		return err
	}
	if err := s.loadCoinTransactionsFromDatabaseLocked(); err != nil {
		return err
	}
	return s.loadDanmakuFromDatabaseLocked()
}

func (s *Store) loadUsersFromDatabaseLocked() error {
	s.users = []User{}
	rows, err := s.db.Query(`SELECT id, username, email, is_admin, avatar_filename, avatar_url,
		created_at, last_login, coins, last_checkin_date, checkin_streak, player_prefs FROM users ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u User
		var isAdmin int
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &isAdmin, &u.AvatarFile, &u.AvatarURL,
			&u.CreatedAt, &u.LastLogin, &u.Coins, &u.LastCheckInDate, &u.CheckInStreak, &u.PlayerPrefs); err != nil {
			return err
		}
		u.IsAdmin = isAdmin != 0
		s.users = append(s.users, u)
	}
	return rows.Err()
}

func (s *Store) loadVideosFromDatabaseLocked() error {
	s.videos = []Video{}
	rows, err := s.db.Query(`SELECT fcv_id, uuid, video_filename, cover_filename, title, description,
		uploader, upload_time, user_id, play_count, like_count, favorite_count, comment_count,
		views_per_day, video_storage_type, video_url, cover_storage_type, cover_url, video_size,
		cover_size, created_at, updated_at, category, coin_count, duration_sec, width, height FROM videos ORDER BY rowid`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.FCVID, &v.UUID, &v.VideoFilename, &v.CoverFilename, &v.Title,
			&v.Description, &v.Uploader, &v.UploadTime, &v.UserID, &v.PlayCount, &v.LikeCount,
			&v.FavoriteCount, &v.CommentCount, &v.ViewsPerDay, &v.VideoStorageType,
			&v.VideoURL, &v.CoverStorageType, &v.CoverURL, &v.VideoSize, &v.CoverSize,
			&v.CreatedAt, &v.UpdatedAt, &v.Category, &v.CoinCount, &v.DurationSec, &v.Width, &v.Height); err != nil {
			rows.Close()
			return err
		}
		s.videos = append(s.videos, v)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	index := make(map[string]int, len(s.videos))
	for i := range s.videos {
		index[s.videos[i].VideoFilename] = i
	}
	loadUsers := func(table string, assign func(*Video, string)) error {
		rows, err := s.db.Query(`SELECT video_filename, user_id FROM ` + table + ` ORDER BY rowid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var filename, userID string
			if err := rows.Scan(&filename, &userID); err != nil {
				return err
			}
			if i, ok := index[filename]; ok {
				assign(&s.videos[i], userID)
			}
		}
		return rows.Err()
	}
	if err := loadUsers("video_likes", func(v *Video, id string) { v.LikedBy = append(v.LikedBy, id) }); err != nil {
		return err
	}
	if err := loadUsers("video_favorites", func(v *Video, id string) { v.FavoritedBy = append(v.FavoritedBy, id) }); err != nil {
		return err
	}
	if err := loadUsers("video_tips", func(v *Video, id string) { v.TippedBy = append(v.TippedBy, id) }); err != nil {
		return err
	}
	// Keep the full-text index in step with the authoritative videos table
	// (including databases created before FTS5 was introduced).
	if _, err := s.db.Exec(`DELETE FROM videos_fts`); err != nil {
		return nil
	}
	stmt, err := s.db.Prepare(`INSERT INTO videos_fts(
		title, description, uploader, category, fcv_id, uuid, video_filename
	) VALUES(?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil
	}
	defer stmt.Close()
	for _, v := range s.videos {
		if _, err := stmt.Exec(ftsSpacedText(v.Title), ftsSpacedText(v.Description),
			ftsSpacedText(v.Uploader), ftsSpacedText(v.Category), v.FCVID, v.UUID, v.VideoFilename); err != nil {
			return nil
		}
	}
	return nil
}

func (s *Store) loadCommentsFromDatabaseLocked() error {
	s.comments = map[string][]Comment{}
	rows, err := s.db.Query(`SELECT video_filename, id, user_id, username, comment_text, comment_time, likes, parent_id, reply_to
		FROM comments ORDER BY video_filename, id`)
	if err != nil {
		return err
	}
	type commentKey struct {
		filename string
		id       int
	}
	index := map[commentKey]int{}
	for rows.Next() {
		var filename string
		var c Comment
		if err := rows.Scan(&filename, &c.ID, &c.UserID, &c.Username, &c.Text, &c.CreatedAt, &c.Likes, &c.ParentID, &c.ReplyTo); err != nil {
			rows.Close()
			return err
		}
		c.VideoID = filename
		index[commentKey{filename, c.ID}] = len(s.comments[filename])
		s.comments[filename] = append(s.comments[filename], c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT video_filename, comment_id, user_id FROM comment_likes ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var filename, userID string
		var id int
		if err := rows.Scan(&filename, &id, &userID); err != nil {
			return err
		}
		if at, ok := index[commentKey{filename, id}]; ok {
			list := s.comments[filename]
			list[at].LikedBy = append(list[at].LikedBy, userID)
			s.comments[filename] = list
		}
	}
	return rows.Err()
}

func (s *Store) loadConfigFromDatabaseLocked() error {
	var (
		title        string
		enabledInt   int
		dav          WebDAVConfig
		crEnabled    int
		cr           CloudreveConfig
		coins        CoinConfig
		moderation   ModerationConfig
		moderationJS string
	)
	err := s.db.QueryRow(`SELECT title, webdav_enabled, webdav_url, webdav_username,
		webdav_password, webdav_root, webdav_public_url, checkin_min, checkin_max, tip_cost,
		moderation_words, max_duration_sec, max_width, max_height,
		cloudreve_enabled, cloudreve_base_url, cloudreve_email, cloudreve_password,
		cloudreve_root, cloudreve_chunk_size_mb
		FROM system_config WHERE id = 1`).Scan(&title, &enabledInt, &dav.URL, &dav.Username,
		&dav.Password, &dav.Root, &dav.PublicURL, &coins.CheckinMin, &coins.CheckinMax, &coins.TipCost,
		&moderationJS, &moderation.MaxDurationSec, &moderation.MaxWidth, &moderation.MaxHeight,
		&crEnabled, &cr.BaseURL, &cr.Email, &cr.Password, &cr.Root, &cr.ChunkSizeMB)
	if errors.Is(err, sql.ErrNoRows) {
		s.config = SystemConfig{Title: "FoxCM", WebDAV: WebDAVConfig{Root: DefaultWebDAVRoot}, Cloudreve: CloudreveConfig{Root: DefaultCloudreveRoot}, Coins: DefaultCoinConfig(), Moderation: DefaultModerationConfig()}
		return nil
	}
	if err != nil {
		return err
	}
	if title == "" {
		title = "FoxCM"
	}
	dav.Enabled = enabledInt != 0
	dav.Normalize()
	if dav.Enabled && dav.Validate() != nil {
		log.Printf("警告: SQLite 中的 WebDAV 配置无效，已暂时禁用；请在后台重新配置后再启用")
		dav.Enabled = false
	}
	cr.Enabled = crEnabled != 0
	cr.Normalize()
	if cr.Enabled && cr.Validate() != nil {
		log.Printf("警告: SQLite 中的 Cdifit 存储配置无效，已暂时禁用；请在后台重新配置后再启用")
		cr.Enabled = false
	}
	coins.Normalize()
	if !coins.Valid() {
		log.Printf("警告: SQLite 中的金币配置无效，已恢复默认值")
		coins = DefaultCoinConfig()
	}
	for _, word := range strings.Split(moderationJS, "\n") {
		if word = strings.TrimSpace(word); word != "" {
			moderation.SensitiveWords = append(moderation.SensitiveWords, word)
		}
	}
	if moderation.MaxDurationSec <= 0 && moderation.MaxWidth <= 0 && moderation.MaxHeight <= 0 {
		moderation = DefaultModerationConfig()
	}
	moderation.Normalize()
	if !moderation.Valid() {
		log.Printf("警告: SQLite 中的内容审核配置无效，已恢复默认值")
		moderation = DefaultModerationConfig()
	}
	s.config = SystemConfig{Title: title, WebDAV: dav, Cloudreve: cr, Coins: coins, Moderation: moderation}
	return nil
}

func (s *Store) loadCoinTransactionsFromDatabaseLocked() error {
	s.coinTx = []CoinTransaction{}
	rows, err := s.db.Query(`SELECT id, user_id, username, kind, amount, balance, note, related_id, created_at
		FROM coin_transactions ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var entry CoinTransaction
		if err := rows.Scan(&entry.ID, &entry.UserID, &entry.Username, &entry.Kind, &entry.Amount,
			&entry.Balance, &entry.Note, &entry.RelatedID, &entry.CreatedAt); err != nil {
			return err
		}
		s.coinTx = append(s.coinTx, entry)
	}
	return rows.Err()
}

func (s *Store) loadDanmakuFromDatabaseLocked() error {
	s.danmaku = map[string][]Danmaku{}
	rows, err := s.db.Query(`SELECT id, video_filename, user_id, username, content, color, mode, time_sec, created_at
		FROM danmaku ORDER BY video_filename, time_sec, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Danmaku
		var filename string
		if err := rows.Scan(&item.ID, &filename, &item.UserID, &item.Username, &item.Content,
			&item.Color, &item.Mode, &item.TimeSec, &item.CreatedAt); err != nil {
			return err
		}
		item.VideoID = filename
		s.danmaku[filename] = append(s.danmaku[filename], item)
	}
	return rows.Err()
}
