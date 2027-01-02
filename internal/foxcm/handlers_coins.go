package foxcm

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *App) handleAPICoinMe(c *gin.Context) {
	user, ok := a.currentUser(c)
	if !ok {
		apiError(c, http.StatusUnauthorized, "请先登录")
		return
	}
	cfg := a.store.Config().Coins
	today := time.Now().Format("2006-01-02")
	transactions := a.store.CoinTransactionsForUser(user.ID, 30)
	for i := range transactions {
		transactions[i].Kind = coinKindLabel(transactions[i].Kind)
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":                true,
		"coins":             user.Coins,
		"checked_in_today":  user.LastCheckInDate == today,
		"last_checkin_date": user.LastCheckInDate,
		"checkin_streak":    user.CheckInStreak,
		"checkin_min":       cfg.CheckinMin,
		"checkin_max":       cfg.CheckinMax,
		"tip_cost":          cfg.TipCost,
		"transactions":      transactions,
	})
}

func (a *App) handleAPICheckIn(c *gin.Context) {
	user, ok := a.currentUser(c)
	if !ok {
		apiError(c, http.StatusUnauthorized, "请先登录")
		return
	}
	cfg := a.store.Config().Coins
	if !cfg.Valid() {
		apiError(c, http.StatusInternalServerError, "签到奖励配置无效，请联系管理员")
		return
	}
	now := time.Now()
	today := now.Format("2006-01-02")
	if user.LastCheckInDate == today {
		apiError(c, http.StatusConflict, errAlreadyCheckedIn.Error())
		return
	}
	rewardFn := a.coinReward
	if rewardFn == nil {
		rewardFn = secureCoinReward
	}
	reward, err := rewardFn(cfg.CheckinMin, cfg.CheckinMax)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "生成签到奖励失败，请稍后重试")
		return
	}
	updated, err := a.store.CheckIn(user.ID, reward, now)
	if err != nil {
		switch {
		case errors.Is(err, errAlreadyCheckedIn):
			apiError(c, http.StatusConflict, err.Error())
		case errors.Is(err, errNotFound):
			apiError(c, http.StatusUnauthorized, "登录状态已失效，请重新登录")
		case errors.Is(err, errInvalidCoinConfig), errors.Is(err, errInvalidCoinReward):
			apiError(c, http.StatusInternalServerError, "签到配置异常，请联系管理员")
		default:
			apiError(c, http.StatusInternalServerError, "签到失败，请稍后重试")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"reward":           reward,
		"coins":            updated.Coins,
		"checkin_streak":   updated.CheckInStreak,
		"checked_in_today": true,
		"message":          "签到成功，领取 " + itoa(reward) + " 枚狐币",
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (a *App) handleAPITipVideo(c *gin.Context) {
	user, ok := a.currentUser(c)
	if !ok {
		apiError(c, http.StatusUnauthorized, "请先登录")
		return
	}
	cost := a.store.Config().Coins.TipCost
	video, updated, err := a.store.TipVideo(c.Param("filename"), user.ID)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			apiError(c, http.StatusNotFound, err.Error())
		case errors.Is(err, errSelfTip), errors.Is(err, errInvalidCoinConfig), errors.Is(err, errUploaderMissing):
			apiError(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, errInsufficientCoins):
			apiError(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, errAlreadyTipped):
			apiError(c, http.StatusConflict, err.Error())
		default:
			apiError(c, http.StatusInternalServerError, "投币失败，请稍后重试")
		}
		return
	}
	if video.UserID != "" && video.UserID != user.ID {
		a.notify(video.UserID, "tip",
			user.Username+" 给你的视频《"+video.Title+"》投了 "+itoa(cost)+" 枚狐币",
			video.PlayURL(), user.ID, user.Username)
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"tipped":     true,
		"coin_count": video.CoinCount,
		"coins":      updated.Coins,
		"cost":       cost,
		"message":    "已投币 " + itoa(cost) + " 枚",
	})
}

func (a *App) handleAdminUpdateCoinConfig(c *gin.Context) {
	var payload struct {
		CheckinMin int `json:"checkin_min"`
		CheckinMax int `json:"checkin_max"`
		TipCost    int `json:"tip_cost"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	cfg := CoinConfig{CheckinMin: payload.CheckinMin, CheckinMax: payload.CheckinMax, TipCost: payload.TipCost}
	if !cfg.Valid() {
		apiError(c, http.StatusBadRequest, "签到奖励需为 1–10000 的整数且最小值不大于最大值；投币价格需为 1–1000")
		return
	}
	if err := a.store.UpdateCoinConfig(cfg); err != nil {
		apiError(c, http.StatusInternalServerError, "保存金币设置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "coins": cfg})
}

func (a *App) handleAdminAdjustCoins(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 256 {
		apiError(c, http.StatusBadRequest, "用户编号无效")
		return
	}
	var payload struct {
		Amount int    `json:"amount"`
		Note   string `json:"note"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "请求数据格式错误")
		return
	}
	user, err := a.store.AdjustCoins(id, payload.Amount, payload.Note)
	if err != nil {
		switch {
		case errors.Is(err, errNotFound):
			apiError(c, http.StatusNotFound, err.Error())
		case errors.Is(err, errInvalidCoinAmount), errors.Is(err, errInsufficientCoins):
			apiError(c, http.StatusBadRequest, err.Error())
		default:
			apiError(c, http.StatusInternalServerError, "调整狐币失败")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "user": user, "coins": user.Coins})
}

func (a *App) handleAdminCoinTransactions(c *gin.Context) {
	page, size := adminPaging(c)
	items, total := a.store.CoinTransactions(strings.TrimSpace(c.Query("q")), strings.TrimSpace(c.Query("kind")), page, size)
	c.JSON(http.StatusOK, adminListResponse(items, total, page, size))
}
