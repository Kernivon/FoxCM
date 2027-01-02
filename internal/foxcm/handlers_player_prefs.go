package foxcm

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type playerPrefs struct {
	Volume  *float64      `json:"volume,omitempty"`
	Muted   *bool         `json:"muted,omitempty"`
	Rate    *float64      `json:"rate,omitempty"`
	Danmaku *danmakuPrefs `json:"danmaku,omitempty"`
}

type danmakuPrefs struct {
	FontSize *float64 `json:"fontSize,omitempty"`
	Opacity  *float64 `json:"opacity,omitempty"`
	Speed    *float64 `json:"speed,omitempty"`
	Margin   []any    `json:"margin,omitempty"`
	Visible  *bool    `json:"visible,omitempty"`
}

const maxPlayerPrefsBytes = 4096

func clampPref(value, min, max float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return min
	}
	return math.Min(max, math.Max(min, value))
}

func (p *playerPrefs) sanitize() {
	if p.Volume != nil {
		*p.Volume = clampPref(*p.Volume, 0, 1)
	}
	if p.Rate != nil {
		*p.Rate = math.Round(clampPref(*p.Rate, 0.25, 4)*100) / 100
	}
	if d := p.Danmaku; d != nil {
		if d.FontSize != nil {
			*d.FontSize = math.Round(clampPref(*d.FontSize, 8, 64))
		}
		if d.Opacity != nil {
			*d.Opacity = clampPref(*d.Opacity, 0.1, 1)
		}
		if d.Speed != nil {
			*d.Speed = clampPref(*d.Speed, 1, 10)
		}
		if len(d.Margin) > 2 {
			d.Margin = d.Margin[:2]
		}
		for i, item := range d.Margin {
			switch value := item.(type) {
			case float64:
				d.Margin[i] = math.Round(clampPref(value, 0, 1000))
			case string:
				trimmed := strings.TrimSpace(value)
				if len(trimmed) > 8 {
					trimmed = trimmed[:8]
				}
				d.Margin[i] = trimmed
			default:
				d.Margin = d.Margin[:i]
			}
		}
	}
}

func (a *App) handleAPIGetPlayerPrefs(c *gin.Context) {
	user, _ := a.currentUser(c)
	prefs := playerPrefs{}
	if strings.TrimSpace(user.PlayerPrefs) != "" {
		_ = json.Unmarshal([]byte(user.PlayerPrefs), &prefs)
	}
	c.JSON(http.StatusOK, gin.H{"prefs": prefs})
}

func (a *App) handleAPISavePlayerPrefs(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload struct {
		Prefs playerPrefs `json:"prefs"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "播放器设置格式不正确")
		return
	}
	payload.Prefs.sanitize()
	raw, err := json.Marshal(payload.Prefs)
	if err != nil || len(raw) > maxPlayerPrefsBytes {
		apiError(c, http.StatusBadRequest, "播放器设置格式不正确")
		return
	}
	if err := a.store.SetUserPlayerPrefs(user.ID, string(raw)); err != nil {
		apiError(c, http.StatusInternalServerError, "保存播放器设置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"prefs": payload.Prefs})
}
