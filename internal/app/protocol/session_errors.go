package protocol

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// LoginErrorResponse 仅向管理端返回已知提示。Apple 的响应正文和网络错误可能含有会话信息。
// 401 保留给本地管理员会话，Apple 登录失败不能触发后台退出。
func LoginErrorResponse(err error) (status int, message string, retryable bool) {
	var coded codedError
	if errors.As(err, &coded) {
		switch coded.code {
		case "apple_credentials_missing", "apple_credentials_invalid", "apple_login_forbidden",
			"invalid_2fa_code", "apple_2fa_rejected", "apple_challenge_expired", "invalid_phone_number_payload",
			"session_login_required", "apple_domain_switch_failed":
			return http.StatusUnprocessableEntity, coded.message, false
		}
		switch coded.status {
		case http.StatusTooManyRequests:
			return http.StatusTooManyRequests, "Apple 验证请求过于频繁，请稍后再试", true
		case http.StatusUnauthorized, http.StatusMisdirectedRequest, 450:
			return http.StatusUnprocessableEntity, "Apple 未接受当前登录状态，请重新登录", false
		}
		if coded.status >= 400 && coded.status < 500 {
			return http.StatusUnprocessableEntity, "Apple 未接受本次验证请求（HTTP " + strconv.Itoa(coded.status) + "），请检查登录信息", false
		}
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		if networkErr.Timeout() {
			return http.StatusFailedDependency, "连接 Apple 服务超时，请稍后重试", true
		}
		return http.StatusFailedDependency, "无法连接 Apple 服务，请检查服务器网络后重试", true
	}
	return http.StatusFailedDependency, "Apple 登录服务未完成验证，请稍后重试", true
}

type SessionFailure struct {
	RequiresLogin bool
	RateLimited   bool
	Temporary     bool
	RetryAfter    time.Duration
}

func ClassifySessionError(err error) SessionFailure {
	var coded codedError
	if !errors.As(err, &coded) {
		var networkError net.Error
		return SessionFailure{Temporary: errors.As(err, &networkError) || isAppleTransientNetworkError(err)}
	}
	return SessionFailure{
		RequiresLogin: coded.status == 401 || coded.status == 421 || coded.status == 450 || coded.code == "apple_account_auth_failed" || coded.code == "apple_account_session_missing" || coded.code == "icloud_session_missing" || coded.code == "session_login_required",
		RateLimited:   coded.status == http.StatusTooManyRequests,
		Temporary:     coded.status >= 500,
		RetryAfter:    coded.retryAfter,
	}
}

func stopSessionRecovery(err error) bool {
	failure := ClassifySessionError(err)
	return failure.RequiresLogin || failure.RateLimited || failure.Temporary || failure.RetryAfter > 0
}

func withHTTPDetails(err error, response *http.Response) error {
	var coded codedError
	if !errors.As(err, &coded) {
		coded = codedError{code: "remote_http_error", message: err.Error(), retryable: true}
	}
	coded.status = response.StatusCode
	value := strings.TrimSpace(response.Header.Get("Retry-After"))
	if seconds, e := strconv.ParseInt(value, 10, 64); e == nil && seconds > 0 {
		// 限制乘法溢出；有效的服务端等待时间不会被本地退避上限截短。
		if seconds > int64((1<<63-1)/time.Second) {
			seconds = int64((1<<63 - 1) / time.Second)
		}
		coded.retryAfter = time.Duration(seconds) * time.Second
	} else if at, e := http.ParseTime(value); e == nil && at.After(time.Now()) {
		coded.retryAfter = time.Until(at)
	}
	return coded
}
