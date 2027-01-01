package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	errAlreadyCheckedIn   = errors.New("今天已经签到过了，明天再来吧")
	errInvalidCoinConfig  = errors.New("签到奖励或投币价格设置无效")
	errInvalidCoinReward  = errors.New("签到奖励超出后台配置范围")
	errInvalidCoinAmount  = errors.New("狐币数量无效")
	errInsufficientCoins  = errors.New("狐币不足，先去每日签到领取吧")
	errAlreadyTipped      = errors.New("你已经为这个视频投过币了")
	errSelfTip            = errors.New("不能给自己的视频投币")
)

const maxCoinAdjustment = 1_000_000

// secureCoinReward returns a cryptographically random integer in [min, max].
func secureCoinReward(min, max int) (int, error) {
	if min < 0 || max < min {
		return 0, errInvalidCoinConfig
	}
	span := int64(max-min) + 1
	n, err := rand.Int(rand.Reader, big.NewInt(span))
	if err != nil {
		return 0, err
	}
	return min + int(n.Int64()), nil
}

func (s *Store) loadCoinTransactionsLocked() error {
	path := filepath.Join(s.dataDir, "coin_transactions.json")
	var entries []CoinTransaction
	found, err := readJSONFile(path, &entries)
	if err != nil {
		return err
	}
	if !found || entries == nil {
		entries = []CoinTransaction{}
	}
	s.coinTx = entries
	return nil
}

func (s *Store) saveCoinTransactionsLocked() error {
	if s.coinTx == nil {
		s.coinTx = []CoinTransaction{}
	}
	return writeJSONAtomic(filepath.Join(s.dataDir, "coin_transactions.json"), s.coinTx)
}

func (s *Store) userIndexLocked(id string) int {
	id = strings.TrimSpace(id)
	for i := range s.users {
		if s.users[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Store) nextCoinTxIDLocked() int {
	maxID := 0
	for _, tx := range s.coinTx {
		if tx.ID > maxID {
			maxID = tx.ID
		}
	}
	return maxID + 1
}

func (s *Store) appendCoinTxLocked(user User, kind string, amount int, note, relatedID string) CoinTransaction {
	tx := CoinTransaction{
		ID:        s.nextCoinTxIDLocked(),
		UserID:    user.ID,
		Username:  user.Username,
		Kind:      kind,
		Amount:    amount,
		Balance:   user.Coins,
		Note:      note,
		RelatedID: relatedID,
		CreatedAt: nowString(),
	}
	s.coinTx = append(s.coinTx, tx)
	return tx
}

// CheckIn awards the pre-generated daily reward exactly once per local calendar
// day. The handler generates reward from the admin-configured inclusive range.
func (s *Store) CheckIn(userID string, reward int, now time.Time) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.config.Coins
	if !cfg.Valid() {
		return User{}, errInvalidCoinConfig
	}
	if reward < cfg.CheckinMin || reward > cfg.CheckinMax {
		return User{}, errInvalidCoinReward
	}
	idx := s.userIndexLocked(userID)
	if idx < 0 {
		return User{}, errNotFound
	}
	today := now.Format("2006-01-02")
	if s.users[idx].LastCheckInDate == today {
		return User{}, errAlreadyCheckedIn
	}
	oldUser := s.users[idx]
	oldTx := append([]CoinTransaction(nil), s.coinTx...)
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	streak := 1
	if oldUser.LastCheckInDate == yesterday && oldUser.CheckInStreak > 0 {
		streak = oldUser.CheckInStreak + 1
	}
	s.users[idx].Coins += reward
	s.users[idx].LastCheckInDate = today
	s.users[idx].CheckInStreak = streak
	s.appendCoinTxLocked(s.users[idx], "checkin", reward, "每日签到奖励", today)
	if err := s.saveUsersLocked(); err != nil {
		s.users[idx] = oldUser
		s.coinTx = oldTx
		return User{}, err
	}
	if err := s.saveCoinTransactionsLocked(); err != nil {
		s.users[idx] = oldUser
		s.coinTx = oldTx
		return User{}, err
	}
	return s.withResolvedAvatar(s.users[idx]), nil
}

// TipVideo transfers one tip (the configured TipCost) from a viewer to the
// uploader. Each user may tip a given video once. Ledger entries are kept even
// if an account is later removed, where they remain useful for auditing.
func (s *Store) TipVideo(filename, userID string) (Video, User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.config.Coins
	if !cfg.Valid() {
		return Video{}, User{}, errInvalidCoinConfig
	}
	vi := s.videoIndexLocked(filename)
	if vi < 0 {
		return Video{}, User{}, errNotFound
	}
	ui := s.userIndexLocked(userID)
	if ui < 0 {
		return Video{}, User{}, errNotFound
	}
	video := &s.videos[vi]
	if video.UserID == userID {
		return Video{}, User{}, errSelfTip
	}
	if video.IsTippedBy(userID) {
		return Video{}, User{}, errAlreadyTipped
	}
	cost := cfg.TipCost
	if s.users[ui].Coins < cost {
		return Video{}, User{}, errInsufficientCoins
	}
	up := s.userIndexLocked(video.UserID)
	oldVideo := video.Copy()
	oldTipper := s.users[ui]
	oldUploader := User{}
	if up >= 0 {
		oldUploader = s.users[up]
	}
	oldTx := append([]CoinTransaction(nil), s.coinTx...)
	rollback := func() {
		s.videos[vi] = oldVideo
		s.users[ui] = oldTipper
		if up >= 0 {
			s.users[up] = oldUploader
		}
		s.coinTx = oldTx
	}
	video.TippedBy = append(video.TippedBy, userID)
	video.CoinCount += cost
	video.UpdatedAt = nowString()
	s.users[ui].Coins -= cost
	s.appendCoinTxLocked(s.users[ui], "tip_spend", -cost, "为视频投币", video.PublicID())
	if up >= 0 {
		s.users[up].Coins += cost
		s.appendCoinTxLocked(s.users[up], "tip_income", cost, "视频收到投币", video.PublicID())
	}
	if err := s.saveVideosLocked(); err != nil {
		rollback()
		return Video{}, User{}, err
	}
	if err := s.saveUsersLocked(); err != nil {
		rollback()
		return Video{}, User{}, err
	}
	if err := s.saveCoinTransactionsLocked(); err != nil {
		rollback()
		return Video{}, User{}, err
	}
	return s.videos[vi].Copy(), s.withResolvedAvatar(s.users[ui]), nil
}

func (s *Store) UpdateCoinConfig(cfg CoinConfig) error {
	if !cfg.Valid() {
		return errInvalidCoinConfig
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.config.Coins
	s.config.Coins = cfg
	if err := s.saveConfigLocked(); err != nil {
		s.config.Coins = old
		return err
	}
	return nil
}

// AdjustCoins applies a manual administrator credit/debit and records why.
func (s *Store) AdjustCoins(userID string, amount int, note string) (User, error) {
	if amount == 0 || amount < -maxCoinAdjustment || amount > maxCoinAdjustment {
		return User{}, errInvalidCoinAmount
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 120 {
		note = string([]rune(note)[:120])
	}
	if note == "" {
		note = "管理员调整"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.userIndexLocked(userID)
	if idx < 0 {
		return User{}, errNotFound
	}
	if s.users[idx].Coins+amount < 0 {
		return User{}, errInsufficientCoins
	}
	oldUser := s.users[idx]
	oldTx := append([]CoinTransaction(nil), s.coinTx...)
	s.users[idx].Coins += amount
	s.appendCoinTxLocked(s.users[idx], "admin_adjust", amount, note, "")
	if err := s.saveUsersLocked(); err != nil {
		s.users[idx] = oldUser
		s.coinTx = oldTx
		return User{}, err
	}
	if err := s.saveCoinTransactionsLocked(); err != nil {
		s.users[idx] = oldUser
		s.coinTx = oldTx
		return User{}, err
	}
	return s.withResolvedAvatar(s.users[idx]), nil
}

// CoinTransactions returns paginated ledger entries newest first. Query matches
// username, note, related video and kind; kind optionally filters exactly.
func (s *Store) CoinTransactions(query, kind string, page, pageSize int) ([]CoinTransaction, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	page, pageSize = normalizePage(page, pageSize)
	q := strings.ToLower(strings.TrimSpace(query))
	kind = strings.TrimSpace(kind)
	filtered := make([]CoinTransaction, 0, len(s.coinTx))
	for i := len(s.coinTx) - 1; i >= 0; i-- {
		tx := s.coinTx[i]
		if kind != "" && tx.Kind != kind {
			continue
		}
		haystack := strings.ToLower(tx.Username + " " + tx.UserID + " " + tx.Note + " " + tx.RelatedID + " " + tx.Kind)
		if q != "" && !strings.Contains(haystack, q) {
			continue
		}
		filtered = append(filtered, tx)
	}
	total := len(filtered)
	start, end := pageBounds(total, page, pageSize)
	out := append([]CoinTransaction(nil), filtered[start:end]...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, total
}

func (s *Store) CoinTransactionsForUser(userID string, limit int) []CoinTransaction {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	out := make([]CoinTransaction, 0, limit)
	for i := len(s.coinTx) - 1; i >= 0 && len(out) < limit; i-- {
		if s.coinTx[i].UserID == userID {
			out = append(out, s.coinTx[i])
		}
	}
	return out
}

func coinKindLabel(kind string) string {
	switch kind {
	case "checkin":
		return "每日签到"
	case "tip_spend":
		return "视频投币"
	case "tip_income":
		return "收到投币"
	case "admin_adjust":
		return "管理员调整"
	default:
		return "狐币变动"
	}
}

func signedCoins(n int) string {
	if n > 0 {
		return fmt.Sprintf("+%d", n)
	}
	return fmt.Sprintf("%d", n)
}
