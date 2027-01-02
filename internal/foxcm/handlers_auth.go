package foxcm

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *App) loginView(c *gin.Context, status int, twoFactor bool, email, next, errMsg string) {
	if twoFactor {
		a.renderPage(c, status, "login.html", "两步验证", gin.H{
			"TwoFactor": true,
			"Next":      safeNext(next),
			"Error":     errMsg,
		})
		return
	}
	a.renderPage(c, status, "login.html", "登录", gin.H{
		"TwoFactor": false,
		"Email":     email,
		"Next":      safeNext(next),
		"Error":     errMsg,
	})
}

func (a *App) handleLoginPage(c *gin.Context) {
	next := safeNext(c.Query("next"))
	if _, ok := a.currentUser(c); ok {
		c.Redirect(http.StatusSeeOther, next)
		return
	}
	a.loginView(c, http.StatusOK, false, "", next, "")
}

func (a *App) handleLoginSubmit(c *gin.Context) {
	if err := c.Request.ParseForm(); err != nil {
		if isBodyTooLarge(err) {
			a.loginView(c, http.StatusRequestEntityTooLarge, false, "", "/", "提交的表单过大")
			return
		}
	}
	email := strings.ToLower(strings.TrimSpace(c.PostForm("email")))
	password := c.PostForm("password")
	next := safeNext(c.PostForm("next"))
	if email == "" || password == "" || !strings.Contains(email, "@") || len(email) > 254 || len(password) > 512 {
		a.loginView(c, http.StatusBadRequest, false, email, next, "请输入有效的邮箱和密码")
		return
	}

	key := clientKey(c, email)
	if !a.limiter.allowed(key) {
		a.loginView(c, http.StatusTooManyRequests, false, email, next, "尝试次数过多，请稍后再试")
		return
	}
	result, err := a.cdifit.Login(c.Request.Context(), email, password)
	if err != nil {
		a.limiter.fail(key)
		status := http.StatusUnauthorized
		if strings.Contains(err.Error(), "无法连接") || strings.Contains(err.Error(), "暂时不可用") {
			status = http.StatusBadGateway
		}
		a.loginView(c, status, false, email, next, err.Error())
		return
	}
	if result.Needs2FA {
		if sess, ok := sessionFrom(c); ok {
			a.sessions.Update(sess.ID, func(s *Session) { s.Pending2FA = result.TwoFASession })
			c.Redirect(http.StatusSeeOther, "/login/2fa?next="+url.QueryEscape(next))
			return
		}
		a.loginView(c, http.StatusBadRequest, false, email, next, "会话已过期，请重新登录")
		return
	}
	// Credentials were accepted: forget earlier failures for this address.
	a.limiter.reset(key)
	a.completeLogin(c, result, next)
}

func (a *App) handleTwoFactorPage(c *gin.Context) {
	next := safeNext(c.Query("next"))
	sess, ok := sessionFrom(c)
	if !ok || sess.Pending2FA == "" {
		c.Redirect(http.StatusSeeOther, "/login")
		return
	}
	if _, logged := a.currentUser(c); logged {
		c.Redirect(http.StatusSeeOther, "/")
		return
	}
	a.loginView(c, http.StatusOK, true, "", next, "")
}

func (a *App) handleTwoFactorSubmit(c *gin.Context) {
	if err := c.Request.ParseForm(); err != nil {
		if isBodyTooLarge(err) {
			a.loginView(c, http.StatusRequestEntityTooLarge, true, "", "/", "提交的表单过大")
			return
		}
	}
	next := safeNext(c.PostForm("next"))
	code := strings.TrimSpace(c.PostForm("code"))
	sess, ok := sessionFrom(c)
	if !ok || sess.Pending2FA == "" {
		a.loginView(c, http.StatusBadRequest, false, "", next, "验证会话已失效，请重新登录")
		return
	}
	if code == "" || len(code) > 32 {
		a.loginView(c, http.StatusBadRequest, true, "", next, "请输入两步验证码")
		return
	}
	key := clientKey(c, "2fa")
	if !a.limiter.allowed(key) {
		a.loginView(c, http.StatusTooManyRequests, true, "", next, "尝试次数过多，请稍后再试")
		return
	}
	result, err := a.cdifit.Verify2FA(c.Request.Context(), sess.Pending2FA, code)
	if err != nil {
		a.limiter.fail(key)
		a.loginView(c, http.StatusUnauthorized, true, "", next, err.Error())
		return
	}
	a.limiter.reset(key)
	a.completeLogin(c, result, next)
}

func (a *App) completeLogin(c *gin.Context, result CdifitLoginResult, next string) {
	user, err := a.store.UpsertCdifitUser(result.User, a.cfg.AdminEmails)
	if err != nil {
		log.Printf("保存 Cdifit 用户失败: %v", err)
		message := "登录成功但保存用户信息失败，请稍后再试"
		if errors.Is(err, errCdifitIDMissing) || errors.Is(err, errCdifitIDConflict) {
			message = err.Error()
		}
		a.loginView(c, http.StatusInternalServerError, false, "", next, message)
		return
	}
	if err := a.establishLogin(c, user, result.Tokens); err != nil {
		log.Printf("创建登录会话失败: %v", err)
		a.loginView(c, http.StatusInternalServerError, false, "", next, "无法创建登录会话，请稍后再试")
		return
	}
	a.flash(c, "success", "欢迎回来，"+user.Username)
	c.Redirect(http.StatusSeeOther, safeNext(next))
}

func (a *App) handleLogout(c *gin.Context) {
	sess, ok := sessionFrom(c)
	if ok && sess.AccessToken != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		a.cdifit.Logout(ctx, sess.AccessToken)
		cancel()
	}
	if ok {
		a.sessions.Destroy(sess.ID)
	}
	a.clearSessionCookie(c)
	fresh, err := a.sessions.Create("", "", "")
	if err == nil {
		a.setSessionCookie(c, fresh.ID)
		c.Set("session", fresh)
		c.Set("sessionID", fresh.ID)
	}
	delete(c.Keys, "currentUser")
	if wantsJSON(c) {
		c.JSON(http.StatusOK, gin.H{"ok": true, "message": "你已安全退出登录", "redirect": "/login"})
		return
	}
	if err == nil {
		a.flash(c, "info", "你已安全退出登录")
	}
	c.Redirect(http.StatusSeeOther, "/login")
}

func (a *App) oauthRedirectURI(c *gin.Context) string {
	if a.cfg.CdifitRedirectURI != "" {
		return a.cfg.CdifitRedirectURI
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host + "/auth/oauth/callback"
}

func (a *App) handleOAuthStart(c *gin.Context) {
	if !a.cfg.OAuthEnabled() {
		a.redirectWithFlash(c, "/login", "warning", "尚未配置 Cdifit OAuth 应用，请使用邮箱密码登录")
		return
	}
	sess := a.ensureSession(c)
	if sess.ID == "" {
		a.redirectWithFlash(c, "/login", "error", "无法初始化 OAuth 登录，请稍后再试")
		return
	}
	state, err := randomToken(24)
	if err != nil {
		a.redirectWithFlash(c, "/login", "error", "无法初始化 OAuth 登录")
		return
	}
	verifier, err := randomToken(48)
	if err != nil {
		a.redirectWithFlash(c, "/login", "error", "无法初始化 OAuth 登录")
		return
	}
	next := safeNext(c.Query("next"))
	a.sessions.Update(sess.ID, func(s *Session) {
		s.OAuthState = state
		s.OAuthVerifier = verifier
		s.OAuthExpires = time.Now().Add(10 * time.Minute)
		s.OAuthNext = next
	})
	redirectURL := a.cdifit.OAuthStartURL(state, verifier, a.oauthRedirectURI(c))
	c.Redirect(http.StatusFound, redirectURL)
}

func (a *App) handleOAuthCallback(c *gin.Context) {
	sess, ok := sessionFrom(c)
	if !ok {
		a.redirectWithFlash(c, "/login", "error", "OAuth 会话已过期，请重新登录")
		return
	}
	state := c.Query("state")
	next := safeNext(sess.OAuthNext)
	storedState := sess.OAuthState
	verifier := sess.OAuthVerifier
	expires := sess.OAuthExpires
	// Consume the state immediately so the callback cannot be replayed.
	a.sessions.Update(sess.ID, func(s *Session) {
		s.OAuthState = ""
		s.OAuthVerifier = ""
		s.OAuthNext = ""
		s.OAuthExpires = time.Time{}
	})
	if c.Query("error") != "" {
		a.redirectWithFlash(c, "/login", "error", "Cdifit 授权被取消或失败")
		return
	}
	if storedState == "" || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(storedState)) != 1 || time.Now().After(expires) {
		a.redirectWithFlash(c, "/login", "error", "OAuth 状态校验失败，请重新发起登录")
		return
	}
	code := strings.TrimSpace(c.Query("code"))
	if code == "" || verifier == "" {
		a.redirectWithFlash(c, "/login", "error", "OAuth 回调缺少授权码")
		return
	}
	tokens, err := a.cdifit.ExchangeOAuthCode(c.Request.Context(), code, verifier, a.oauthRedirectURI(c))
	if err != nil {
		log.Printf("OAuth 换取令牌失败: %v", err)
		a.redirectWithFlash(c, "/login", "error", "Cdifit 授权失败："+err.Error())
		return
	}
	user, err := a.cdifit.UserInfo(c.Request.Context(), tokens.AccessToken)
	if err != nil {
		log.Printf("OAuth 获取用户信息失败: %v", err)
		a.redirectWithFlash(c, "/login", "error", "无法从 Cdifit 获取用户信息，请稍后再试")
		return
	}
	a.completeLogin(c, CdifitLoginResult{User: user, Tokens: tokens}, next)
}
