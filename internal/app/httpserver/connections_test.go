package httpserver

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"small-apple-mail/internal/app/domain"
)

func TestOptionalConnectionToggleRequiresAdminAndPreservesSecrets(t *testing.T) {
	server, store := testServer(t)
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "test@example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertConnection(ctx, account.ID, domain.ConnectionAppleAccount, domain.ConnectionHealthy, "", `{"token":"private-test-secret"}`, ""); err != nil {
		t.Fatal(err)
	}
	path := server.URL + "/api/admin/accounts/" + account.ID + "/connections/apple_account/enabled"
	cookie, csrf := login(t, server)
	cases := []struct {
		name, path string
		body       any
		auth, csrf bool
		status     int
	}{
		{"未登录", path, map[string]any{"enabled": false}, false, false, 401},
		{"缺少 CSRF", path, map[string]any{"enabled": false}, true, false, 403},
		{"缺少 enabled", path, map[string]any{}, true, true, 400},
		{"非备用通道", strings.Replace(path, "apple_account", "icloud_web", 1), map[string]any{"enabled": false}, true, true, 400},
		{"停用", path, map[string]any{"enabled": false}, true, true, 200},
		{"启用", path, map[string]any{"enabled": true}, true, true, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var auth *http.Cookie
			if tc.auth {
				auth = cookie
			}
			token := ""
			if tc.csrf {
				token = csrf
			}
			response, out := doJSON(t, server.Client(), "PATCH", tc.path, tc.body, auth, token)
			if response.StatusCode != tc.status {
				t.Fatalf("status=%d want=%d error=%+v", response.StatusCode, tc.status, out.Error)
			}
			if strings.Contains(string(out.Data), "private-test-secret") || strings.Contains(string(out.Data), "secret_json") {
				t.Fatal("切换接口泄漏凭据")
			}
		})
	}
	got, err := store.ConnectionSecret(ctx, account.ID, domain.ConnectionAppleAccount)
	if err != nil || got.Status != domain.ConnectionChecking || !strings.Contains(got.SecretJSON, "private-test-secret") {
		t.Fatal("切换丢失凭据或未等待维护", err)
	}
}

type appleLoginTransport int

func (status appleLoginTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if status == 0 {
		return nil, context.DeadlineExceeded
	}
	return &http.Response{
		Request: r, StatusCode: int(status), Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{"message":"synthetic-private-data"}`)),
	}, nil
}

func TestAppleLoginErrorsRemainJSON(t *testing.T) {
	server, store := testServer(t)
	account, err := store.CreateAccount(t.Context(), "test@example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := login(t, server)
	path := server.URL + "/api/admin/accounts/" + account.ID + "/connections/icloud_web"
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	for _, tc := range []struct {
		upstream appleLoginTransport
		status   int
		message  string
		retry    bool
	}{
		{401, 422, "重新登录", false},
		{403, 422, "403", false},
		{429, 429, "频繁", true},
		{502, 424, "Apple", true},
		{0, 424, "超时", true},
	} {
		http.DefaultTransport = tc.upstream
		res, out := doJSON(t, server.Client(), "PUT", path, map[string]string{"apple_id": "test@example.com", "password": "synthetic"}, cookie, csrf)
		if res.StatusCode != tc.status || out.Error == nil || out.Error.Code != "apple_login_failed" || out.Error.Retryable != tc.retry ||
			!strings.Contains(out.Error.Message, tc.message) || strings.Contains(out.Error.Message, "synthetic-private-data") || strings.Contains(out.Error.Message, "https://") ||
			out.Error.RequestID == "" || out.Error.RequestID != res.Header.Get("X-Request-ID") {
			t.Errorf("Apple 返回 %d，后台状态 %d，正文长度 %d，错误 %+v", tc.upstream, res.StatusCode, res.ContentLength, out.Error)
		}
	}
	res, out := doJSON(t, server.Client(), "POST", path+"/verify", map[string]string{"pending_id": "expired", "code": "123456"}, cookie, csrf)
	if res.StatusCode != 422 || out.Error == nil || out.Error.Code != "apple_2fa_failed" || out.Error.Retryable || !strings.Contains(out.Error.Message, "重新登录") {
		t.Fatalf("过期验证码未返回可操作提示: %d %+v", res.StatusCode, out.Error)
	}
}
