package foxcm

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func commentJSON(c Comment, viewer User) gin.H {
	return gin.H{
		"id":                c.ID,
		"video_id":          c.VideoID,
		"user_id":           c.UserID,
		"username":          c.Username,
		"comment_text":      c.Text,
		"created_at":        c.CreatedAt,
		"likes":             c.Likes,
		"liked":             c.IsLikedBy(viewer.ID),
		"parent_id":         c.ParentID,
		"reply_to_username": c.ReplyTo,
		"can_delete":        viewer.ID != "" && (c.UserID == viewer.ID || viewer.IsAdmin),
	}
}

func (a *App) handleAPIPlay(c *gin.Context) {
	video, ok := a.store.GetVideo(c.Param("filename"))
	if !ok {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	// Count at most one play per viewer and video per window so refreshes and
	// retries cannot inflate the counter.
	key := "session:" + c.GetString("sessionID") + "|" + video.VideoFilename
	if c.GetString("sessionID") == "" {
		key = "client:" + clientKey(c, video.VideoFilename)
	}
	if !a.plays.allow(key) {
		c.JSON(http.StatusOK, gin.H{
			"play_count":    video.PlayCount,
			"views_per_day": video.ViewsPerDay,
		})
		return
	}
	video, err := a.store.RecordPlay(video.VideoFilename)
	if err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"play_count":    video.PlayCount,
		"views_per_day": video.ViewsPerDay,
	})
}

func (a *App) handleAPIToggleVideoLike(c *gin.Context) {
	user, _ := a.currentUser(c)
	count, liked, err := a.store.ToggleVideoLike(c.Param("filename"), user.ID)
	if err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"like_count": count, "liked": liked})
}

func (a *App) handleAPIToggleVideoFavorite(c *gin.Context) {
	user, _ := a.currentUser(c)
	count, favorited, err := a.store.ToggleVideoFavorite(c.Param("filename"), user.ID)
	if err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"favorite_count": count, "favorited": favorited})
}

type commentPayload struct {
	Text     string `json:"comment_text"`
	TextAlt  string `json:"text"`
	ParentID int    `json:"parent_id"`
}

func (a *App) handleAPIAddComment(c *gin.Context) {
	user, _ := a.currentUser(c)
	var payload commentPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		apiError(c, http.StatusBadRequest, "评论内容格式不正确")
		return
	}
	text := strings.TrimSpace(payload.Text)
	if text == "" {
		text = strings.TrimSpace(payload.TextAlt)
	}
	if text == "" || runeLen(text) > 500 {
		apiError(c, http.StatusBadRequest, "评论不能为空且不能超过 500 个字符")
		return
	}
	if err := a.checkUserText(text); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	comment, err := a.store.AddReplyComment(c.Param("filename"), user, text, payload.ParentID)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errNotFound) {
			status = http.StatusNotFound
		}
		apiError(c, status, err.Error())
		return
	}
	if comment.ParentID > 0 {
		video, _ := a.store.GetVideo(c.Param("filename"))
		for _, parent := range a.store.CommentsForVideo(comment.VideoID) {
			if parent.ID != comment.ParentID {
				continue
			}
			if parent.UserID != "" && parent.UserID != user.ID {
				excerpt := []rune(text)
				if len(excerpt) > 60 {
					excerpt = append(excerpt[:60], '…')
				}
				link := video.PlayURL() + "#comments"
				a.notify(parent.UserID, "reply",
					user.Username+" 回复了你的评论："+string(excerpt), link, user.ID, user.Username)
			}
			break
		}
	}
	c.JSON(http.StatusCreated, gin.H{"id": comment.ID, "comment": commentJSON(comment, user)})
}

func (a *App) handleAPIDeleteComment(c *gin.Context) {
	user, _ := a.currentUser(c)
	filename := c.Param("filename")
	commentID, err := strconv.Atoi(c.Param("id"))
	if err != nil || commentID <= 0 {
		apiError(c, http.StatusBadRequest, "评论编号无效")
		return
	}
	found := false
	ownerID := ""
	for _, comment := range a.store.CommentsForVideo(filename) {
		if comment.ID == commentID {
			found = true
			ownerID = comment.UserID
			break
		}
	}
	if !found {
		apiError(c, http.StatusNotFound, errNotFound.Error())
		return
	}
	if ownerID != user.ID && !user.IsAdmin {
		apiError(c, http.StatusForbidden, "只能删除自己的评论")
		return
	}
	if _, err := a.store.DeleteComment(filename, commentID); err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func (a *App) handleAPIToggleCommentLike(c *gin.Context) {
	user, _ := a.currentUser(c)
	commentID, err := strconv.Atoi(c.Param("id"))
	if err != nil || commentID <= 0 {
		apiError(c, http.StatusBadRequest, "评论编号无效")
		return
	}
	comment, err := a.store.ToggleCommentLike(c.Param("filename"), commentID, user.ID)
	if err != nil {
		apiError(c, http.StatusNotFound, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"likes": comment.Likes, "liked": comment.IsLikedBy(user.ID)})
}
