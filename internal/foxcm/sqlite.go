package foxcm

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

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
		checkin_streak INTEGER NOT NULL DEFAULT 0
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
		coin_count INTEGER NOT NULL DEFAULT 0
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
		checkin_min INTEGER NOT NULL DEFAULT 1,
		checkin_max INTEGER NOT NULL DEFAULT 5,
		tip_cost INTEGER NOT NULL DEFAULT 1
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
}

func (s *Store) ensureDatabaseLocked() error {
	if s.db != nil {
		return nil
	}
	if err := os.MkdirAll(s.dataDir, 0755); err != nil {
		return err
	}
	path := filepath.Join(s.dataDir, sqliteDatabaseFile)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}
	db.SetMaxOpenConns(1)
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
	_ = os.Chmod(path, 0600)
	s.db = db
	return nil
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
		created_at, last_login, coins, last_checkin_date, checkin_streak
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, u := range s.users {
		if _, err := stmt.Exec(u.ID, u.Username, u.Email, boolToInt(u.IsAdmin), u.AvatarFile,
			u.AvatarURL, u.CreatedAt, u.LastLogin, u.Coins, u.LastCheckInDate, u.CheckInStreak); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) writeVideosLocked(tx *sql.Tx) error {
	if s.videos == nil {
		s.videos = []Video{}
	}
	for _, table := range []string{"video_likes", "video_favorites", "video_tips", "videos"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return err
		}
	}
	videoStmt, err := tx.Prepare(`INSERT INTO videos(
		fcv_id, uuid, video_filename, cover_filename, title, description, uploader,
		upload_time, user_id, play_count, like_count, favorite_count, comment_count,
		views_per_day, video_storage_type, video_url, cover_storage_type, cover_url,
		video_size, cover_size, created_at, updated_at, category, coin_count
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer videoStmt.Close()
	likeStmt, err := tx.Prepare(`INSERT OR IGNORE INTO video_likes(video_filename, user_id) VALUES(?, ?)`)
	if err != nil {
		return err
	}
	defer likeStmt.Close()
	favoriteStmt, err := tx.Prepare(`INSERT OR IGNORE INTO video_favorites(video_filename, user_id) VALUES(?, ?)`)
	if err != nil {
		return err
	}
	defer favoriteStmt.Close()
	tipStmt, err := tx.Prepare(`INSERT OR IGNORE INTO video_tips(video_filename, user_id) VALUES(?, ?)`)
	if err != nil {
		return err
	}
	defer tipStmt.Close()
	for _, v := range s.videos {
		if _, err := videoStmt.Exec(v.FCVID, v.UUID, v.VideoFilename, v.CoverFilename, v.Title,
			v.Description, v.Uploader, v.UploadTime, v.UserID, v.PlayCount, v.LikeCount,
			v.FavoriteCount, v.CommentCount, v.ViewsPerDay, v.VideoStorageType, v.VideoURL,
			v.CoverStorageType, v.CoverURL, v.VideoSize, v.CoverSize, v.CreatedAt,
			v.UpdatedAt, v.Category, v.CoinCount); err != nil {
			return err
		}
		for _, userID := range v.LikedBy {
			if _, err := likeStmt.Exec(v.VideoFilename, userID); err != nil {
				return err
			}
		}
		for _, userID := range v.FavoritedBy {
			if _, err := favoriteStmt.Exec(v.VideoFilename, userID); err != nil {
				return err
			}
		}
		for _, userID := range v.TippedBy {
			if _, err := tipStmt.Exec(v.VideoFilename, userID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) writeCommentsLocked(tx *sql.Tx) error {
	for _, table := range []string{"comment_likes", "comments"} {
		if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
			return err
		}
	}
	commentStmt, err := tx.Prepare(`INSERT INTO comments(
		video_filename, id, user_id, username, comment_text, comment_time, likes
	) VALUES(?, ?, ?, ?, ?, ?, ?)`)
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
			if _, err := commentStmt.Exec(filename, c.ID, c.UserID, c.Username, c.Text, c.CreatedAt, c.Likes); err != nil {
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
	coins := s.config.Coins
	_, err := tx.Exec(`INSERT INTO system_config(
		id, title, webdav_enabled, webdav_url, webdav_username, webdav_password,
		webdav_root, webdav_public_url, checkin_min, checkin_max, tip_cost
	) VALUES(1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		title = excluded.title,
		webdav_enabled = excluded.webdav_enabled,
		webdav_url = excluded.webdav_url,
		webdav_username = excluded.webdav_username,
		webdav_password = excluded.webdav_password,
		webdav_root = excluded.webdav_root,
		webdav_public_url = excluded.webdav_public_url,
		checkin_min = excluded.checkin_min,
		checkin_max = excluded.checkin_max,
		tip_cost = excluded.tip_cost`,
		s.config.Title, boolToInt(dav.Enabled), dav.URL, dav.Username, dav.Password, dav.Root,
		dav.PublicURL, coins.CheckinMin, coins.CheckinMax, coins.TipCost)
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
		created_at, last_login, coins, last_checkin_date, checkin_streak FROM users ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var u User
		var isAdmin int
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &isAdmin, &u.AvatarFile, &u.AvatarURL,
			&u.CreatedAt, &u.LastLogin, &u.Coins, &u.LastCheckInDate, &u.CheckInStreak); err != nil {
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
		cover_size, created_at, updated_at, category, coin_count FROM videos ORDER BY rowid`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.FCVID, &v.UUID, &v.VideoFilename, &v.CoverFilename, &v.Title,
			&v.Description, &v.Uploader, &v.UploadTime, &v.UserID, &v.PlayCount, &v.LikeCount,
			&v.FavoriteCount, &v.CommentCount, &v.ViewsPerDay, &v.VideoStorageType,
			&v.VideoURL, &v.CoverStorageType, &v.CoverURL, &v.VideoSize, &v.CoverSize,
			&v.CreatedAt, &v.UpdatedAt, &v.Category, &v.CoinCount); err != nil {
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
	return loadUsers("video_tips", func(v *Video, id string) { v.TippedBy = append(v.TippedBy, id) })
}

func (s *Store) loadCommentsFromDatabaseLocked() error {
	s.comments = map[string][]Comment{}
	rows, err := s.db.Query(`SELECT video_filename, id, user_id, username, comment_text, comment_time, likes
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
		if err := rows.Scan(&filename, &c.ID, &c.UserID, &c.Username, &c.Text, &c.CreatedAt, &c.Likes); err != nil {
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
		title      string
		enabledInt int
		dav        WebDAVConfig
		coins      CoinConfig
	)
	err := s.db.QueryRow(`SELECT title, webdav_enabled, webdav_url, webdav_username,
		webdav_password, webdav_root, webdav_public_url, checkin_min, checkin_max, tip_cost
		FROM system_config WHERE id = 1`).Scan(&title, &enabledInt, &dav.URL, &dav.Username,
		&dav.Password, &dav.Root, &dav.PublicURL, &coins.CheckinMin, &coins.CheckinMax, &coins.TipCost)
	if errors.Is(err, sql.ErrNoRows) {
		s.config = SystemConfig{Title: "FoxCM", WebDAV: WebDAVConfig{Root: DefaultWebDAVRoot}, Coins: DefaultCoinConfig()}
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
	coins.Normalize()
	if !coins.Valid() {
		log.Printf("警告: SQLite 中的金币配置无效，已恢复默认值")
		coins = DefaultCoinConfig()
	}
	s.config = SystemConfig{Title: title, WebDAV: dav, Coins: coins}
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
