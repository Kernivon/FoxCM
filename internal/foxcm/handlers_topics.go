package foxcm

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

func (a *App) handleTopicsPage(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	if runeLen(query) > 100 {
		query = string([]rune(query)[:100])
	}
	a.renderPage(c, http.StatusOK, "topics.html", "话题", gin.H{
		"Topics": a.store.Topics(query),
		"Query":  query,
	})
}

func (a *App) handleTopicDetailPage(c *gin.Context) {
	name := c.Param("name")
	topic, videos, mentions, ok := a.store.TopicDetail(name)
	if !ok {
		a.renderError(c, http.StatusNotFound, "话题不存在", "这个话题还没有被创建，试着在内容里写 #"+name+" 来创建它。")
		return
	}
	a.renderPage(c, http.StatusOK, "topic.html", "#"+topic.Name, gin.H{
		"Topic":    topic,
		"Videos":   videos,
		"Mentions": mentions,
	})
}

func (a *App) handleAPITopics(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	if runeLen(query) > 100 {
		query = string([]rune(query)[:100])
	}
	c.JSON(http.StatusOK, gin.H{"items": a.store.Topics(query)})
}

// handleCreateTopic lets any logged-in user create a topic explicitly. It
// accepts both HTML form posts (redirect back to the topic page) and JSON API
// calls (/api/topics).
func (a *App) handleCreateTopic(c *gin.Context) {
	isAPI := strings.HasPrefix(c.Request.URL.Path, "/api/") || wantsJSON(c)
	raw := ""
	if strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "application/json") {
		var payload struct {
			Name string `json:"name"`
		}
		if err := c.ShouldBindJSON(&payload); err != nil {
			if isAPI {
				apiError(c, http.StatusBadRequest, "话题名称格式不正确")
			} else {
				a.flash(c, "danger", "话题名称格式不正确")
				c.Redirect(http.StatusSeeOther, "/topics")
			}
			return
		}
		raw = payload.Name
	} else {
		raw = c.PostForm("name")
	}
	user, _ := a.currentUser(c)
	topic, existed, err := a.store.CreateTopic(raw, user)
	if err != nil {
		if isAPI {
			if errors.Is(err, errInvalidTopicName) {
				apiError(c, http.StatusBadRequest, err.Error())
			} else {
				apiError(c, http.StatusInternalServerError, "创建话题失败")
			}
			return
		}
		if errors.Is(err, errInvalidTopicName) {
			a.flash(c, "danger", err.Error())
		} else {
			a.flash(c, "danger", "创建话题失败，请稍后重试")
		}
		c.Redirect(http.StatusSeeOther, "/topics")
		return
	}
	if isAPI {
		status := http.StatusCreated
		if existed {
			status = http.StatusOK
		}
		c.JSON(status, gin.H{"ok": true, "topic": topic, "existed": existed})
		return
	}
	if existed {
		a.flash(c, "info", "话题 #"+topic.Name+" 已存在")
	} else {
		a.flash(c, "success", "已创建话题 #"+topic.Name)
	}
	c.Redirect(http.StatusSeeOther, "/topics/"+url.PathEscape(topic.Name))
}
