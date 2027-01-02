package foxcm

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

func canManageVideo(user User, video Video) bool {
	return user.IsAdmin || (user.ID != "" && user.ID == video.UserID)
}

func ownerJSONError(c *gin.Context, status int, message string) bool {
	if !wantsJSON(c) {
		return false
	}
	c.JSON(status, gin.H{"error": message})
	return true
}

func absoluteRequestURL(c *gin.Context, path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	host := strings.TrimSpace(c.Request.Host)
	if host == "" {
		return path
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")); forwarded != "" {
		if first := strings.TrimSpace(strings.Split(forwarded, ",")[0]); first == "https" || first == "http" {
			scheme = first
		}
	}
	return scheme + "://" + host + path
}

func videoMetaDescription(video Video) string {
	text := strings.Join(strings.Fields(video.Description), " ")
	if text == "" {
		text = "在 FoxCM 观看《" + video.Title + "》，分享此刻的精彩画面。"
	}
	runes := []rune(text)
	if len(runes) > 160 {
		text = string(runes[:160]) + "…"
	}
	return text
}

func (a *App) handleFavoritesPage(c *gin.Context) {
	user, _ := a.currentUser(c)
	all := a.store.FavoriteVideos(user.ID)
	page := parseIntDefault(c.Query("page"), 1)
	paged, total, pages, current := paginateVideos(all, page, pageSize)
	a.renderPage(c, http.StatusOK, "favorites.html", "我的收藏", gin.H{
		"Videos":     paged,
		"Total":      total,
		"Page":       current,
		"TotalPages": pages,
		"HasPrev":    current > 1,
		"HasNext":    current < pages,
		"PrevPage":   current - 1,
		"NextPage":   current + 1,
	})
}

func (a *App) renderVideoEdit(c *gin.Context, status int, video Video, errMsg, title, description, category string) {
	if category == "" {
		category = video.Category
	}
	categories := make([]string, 0, len(allowedCategories)+1)
	categories = append(categories, allowedCategories...)
	hasCategory := false
	for _, item := range categories {
		if item == category {
			hasCategory = true
			break
		}
	}
	if category != "" && !hasCategory {
		categories = append(categories, category)
	}
	a.renderPage(c, status, "edit.html", "编辑视频", gin.H{
		"Video":           video,
		"Categories":      categories,
		"Error":           errMsg,
		"FormTitle":       title,
		"FormDescription": description,
		"FormCategory":    category,
	})
}

func (a *App) handleVideoEditPage(c *gin.Context) {
	user, _ := a.currentUser(c)
	video, ok := a.store.GetVideo(c.Param("filename"))
	if !ok {
		if ownerJSONError(c, http.StatusNotFound, "视频不存在，可能已被删除，或者链接有误。") {
			return
		}
		a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
		return
	}
	if !canManageVideo(user, video) {
		if ownerJSONError(c, http.StatusForbidden, "只能编辑你自己上传的视频。") {
			return
		}
		a.renderError(c, http.StatusForbidden, "无权编辑", "只能编辑你自己上传的视频。")
		return
	}
	a.renderVideoEdit(c, http.StatusOK, video, "", video.Title, video.Description, video.Category)
}

func (a *App) handleVideoEditSubmit(c *gin.Context) {
	user, _ := a.currentUser(c)
	video, ok := a.store.GetVideo(c.Param("filename"))
	if !ok {
		a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
		return
	}
	if !canManageVideo(user, video) {
		a.renderError(c, http.StatusForbidden, "无权编辑", "只能编辑你自己上传的视频。")
		return
	}
	title := strings.TrimSpace(c.PostForm("title"))
	description := strings.TrimSpace(c.PostForm("description"))
	category := strings.TrimSpace(c.PostForm("category"))
	if title == "" || runeLen(title) > 100 {
		if ownerJSONError(c, http.StatusBadRequest, "标题不能为空且不能超过 100 个字符") {
			return
		}
		a.renderVideoEdit(c, http.StatusBadRequest, video, "标题不能为空且不能超过 100 个字符", title, description, category)
		return
	}
	if runeLen(description) > 5000 {
		if ownerJSONError(c, http.StatusBadRequest, "描述不能超过 5000 个字符") {
			return
		}
		a.renderVideoEdit(c, http.StatusBadRequest, video, "描述不能超过 5000 个字符", title, description, category)
		return
	}
	if category != video.Category && !isAllowedCategory(category) {
		if ownerJSONError(c, http.StatusBadRequest, "视频分类无效") {
			return
		}
		a.renderVideoEdit(c, http.StatusBadRequest, video, "视频分类无效", title, description, category)
		return
	}
	if err := a.checkUserText(title + " " + description); err != nil {
		if ownerJSONError(c, http.StatusBadRequest, err.Error()) {
			return
		}
		a.renderVideoEdit(c, http.StatusBadRequest, video, err.Error(), title, description, category)
		return
	}
	updated, err := a.store.UpdateVideo(video.PublicID(), title, description, category)
	if err != nil {
		if errors.Is(err, errNotFound) {
			if ownerJSONError(c, http.StatusNotFound, "视频不存在，可能已被删除，或者链接有误。") {
				return
			}
			a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
			return
		}
		if errors.Is(err, errInvalidCategory) {
			if ownerJSONError(c, http.StatusBadRequest, err.Error()) {
				return
			}
			a.renderVideoEdit(c, http.StatusBadRequest, video, err.Error(), title, description, category)
			return
		}
		if ownerJSONError(c, http.StatusInternalServerError, "保存失败，请稍后再试") {
			return
		}
		a.renderVideoEdit(c, http.StatusInternalServerError, video, "保存失败，请稍后再试", title, description, category)
		return
	}
	if wantsJSON(c) {
		a.flash(c, "success", "视频信息已更新")
		c.JSON(http.StatusOK, gin.H{
			"ok":          true,
			"message":     "视频信息已更新",
			"redirect":    updated.PlayURL(),
			"public_id":   updated.PublicID(),
			"title":       updated.Title,
			"category":    updated.Category,
			"description": updated.Description,
		})
		return
	}
	a.redirectWithFlash(c, updated.PlayURL(), "success", "视频信息已更新")
}

func (a *App) handleVideoDeleteSubmit(c *gin.Context) {
	user, _ := a.currentUser(c)
	video, ok := a.store.GetVideo(c.Param("filename"))
	if !ok {
		if ownerJSONError(c, http.StatusNotFound, "视频不存在，可能已被删除，或者链接有误。") {
			return
		}
		a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
		return
	}
	if !canManageVideo(user, video) {
		if ownerJSONError(c, http.StatusForbidden, "只能删除你自己上传的视频。") {
			return
		}
		a.renderError(c, http.StatusForbidden, "无权删除", "只能删除你自己上传的视频。")
		return
	}
	deleted, err := a.store.DeleteVideo(video.PublicID())
	if err != nil {
		if errors.Is(err, errNotFound) {
			if ownerJSONError(c, http.StatusNotFound, "视频不存在，可能已被删除，或者链接有误。") {
				return
			}
			a.renderError(c, http.StatusNotFound, "视频不存在", "这个视频可能已被删除，或者链接有误。")
			return
		}
		if ownerJSONError(c, http.StatusInternalServerError, "删除视频时出现错误，请稍后再试。") {
			return
		}
		a.renderError(c, http.StatusInternalServerError, "删除失败", "删除视频时出现错误，请稍后再试。")
		return
	}
	warnings := a.cleanupRecordMedia(deleted)
	profileID := user.ID
	if deleted.UserID != "" {
		profileID = deleted.UserID
	}
	target := "/user/" + url.PathEscape(profileID)
	a.flash(c, "success", "视频已删除")
	if len(warnings) > 0 {
		a.flash(c, "info", "视频记录已删除，但有部分媒体文件未能清理："+strings.Join(warnings, "；"))
	}
	if wantsJSON(c) {
		c.JSON(http.StatusOK, gin.H{
			"ok":          true,
			"message":     "视频已删除",
			"redirect":    target,
			"profile_url": target,
			"public_id":   deleted.PublicID(),
			"warnings":    warnings,
		})
		return
	}
	c.Redirect(http.StatusSeeOther, target)
}
