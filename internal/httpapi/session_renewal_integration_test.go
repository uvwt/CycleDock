package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/auth"
)

// findShellSessionCookie 取响应里的会话 Cookie，缺失时返回 nil，
// 便于断言「本次响应到底有没有重设 Cookie」。
func findShellSessionCookie(response *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == sessionCookieName {
			return cookie
		}
	}
	return nil
}

func TestWebSessionRenewalRefreshesBrowserCookie(t *testing.T) {
	handler, pool, _ := newHTTPIntegration(t)

	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: got %d body=%s", login.Code, login.Body.String())
	}
	cookie := findShellSessionCookie(login)
	if cookie == nil || cookie.Value == "" {
		t.Fatalf("login did not set the session cookie: headers=%v", login.Header())
	}

	// 新鲜会话远高于续期阈值：只读路径，不得给浏览器下发新的 Set-Cookie。
	me := doJSON(t, handler, http.MethodGet, "/api/v1/me", nil, cookie, nil)
	if me.Code != http.StatusOK {
		t.Fatalf("me with fresh session: got %d body=%s", me.Code, me.Body.String())
	}
	if findShellSessionCookie(me) != nil {
		t.Fatal("fresh session must not reset the browser cookie")
	}

	// 剩余有效期进入续期阈值：服务端会话被推后，浏览器 Cookie 必须同步重设，
	// 否则会出现服务端会话仍有效、Cookie 先失效的强制重登。
	now := time.Now().UTC()
	if _, err := pool.Exec(context.Background(), "UPDATE web_sessions SET expires_at = $1", now.Add(time.Hour)); err != nil {
		t.Fatalf("shorten web session expiry: %v", err)
	}
	renewed := doJSON(t, handler, http.MethodGet, "/api/v1/me", nil, cookie, nil)
	if renewed.Code != http.StatusOK {
		t.Fatalf("me with renewable session: got %d body=%s", renewed.Code, renewed.Body.String())
	}
	refreshed := findShellSessionCookie(renewed)
	if refreshed == nil {
		t.Fatal("renewed session did not refresh the browser cookie")
	}
	if refreshed.Value != cookie.Value {
		t.Fatal("renewed cookie must keep the same session token")
	}
	if expiredBefore := now.Add(auth.DefaultSessionTTL - 10*time.Minute); refreshed.Expires.Before(expiredBefore) {
		t.Fatalf("renewed cookie expires at %s, want at least %s", refreshed.Expires, expiredBefore)
	}
	if refreshed.MaxAge < int((auth.DefaultSessionTTL - 10*time.Minute).Seconds()) {
		t.Fatalf("renewed cookie max-age = %d seconds, want near %s", refreshed.MaxAge, auth.DefaultSessionTTL)
	}

	var storedExpiry time.Time
	if err := pool.QueryRow(context.Background(), "SELECT expires_at FROM web_sessions").Scan(&storedExpiry); err != nil {
		t.Fatalf("load renewed web session expiry: %v", err)
	}
	if storedExpiry.Before(now.Add(auth.DefaultSessionTTL - 10*time.Minute)) {
		t.Fatalf("server-side session expiry %s was not extended", storedExpiry)
	}

	// 过期会话必须继续返回 401，续期逻辑不能把它救活。
	if _, err := pool.Exec(context.Background(), "UPDATE web_sessions SET expires_at = $1", now.Add(-time.Hour)); err != nil {
		t.Fatalf("expire web session: %v", err)
	}
	expired := doJSON(t, handler, http.MethodGet, "/api/v1/me", nil, cookie, nil)
	if expired.Code != http.StatusUnauthorized {
		t.Fatalf("me with expired session: got %d body=%s", expired.Code, expired.Body.String())
	}
}
