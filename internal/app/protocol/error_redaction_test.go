package protocol

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtocolHTTPErrorsDoNotExposeCredentials(t *testing.T) {
	for _, body := range []string{
		`{"token":"test-private-token","password":"test-private-password","cookies":["test-private-cookie"],"message":"temporary failure"}`,
		`<html>upstream error: token=test-private-token</html>`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)
		apple := &AppleAuthClient{httpClient: server.Client()}
		_, _, appleErr := apple.do(context.Background(), &appleAuthSession{}, http.MethodGet, server.URL, nil, nil, nil, false)
		cloud := &ICloudClient{client: server.Client()}
		cloudErr := cloud.callEnvelope(context.Background(), ICloudSession{}, http.MethodGet, server.URL, nil, nil)
		for _, err := range []error{appleErr, cloudErr} {
			if err == nil || strings.Contains(err.Error(), "test-private-") || !strings.Contains(err.Error(), "502") {
				t.Fatalf("协议错误未安全保留诊断信息: %v", err)
			}
		}
	}
}

func TestAppleVerificationErrors(t *testing.T) {
	for _, tc := range []struct {
		upstream, status int
		hint             string
		retry            bool
	}{
		{400, 422, "验证码", false},
		{401, 422, "验证码", false},
		{403, 422, "验证码", false},
		{429, 429, "频繁", true},
		{503, 424, "稍后重试", true},
	} {
		client := &AppleAuthClient{httpClient: &http.Client{Transport: sessionTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{Request: r, StatusCode: tc.upstream, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"message":"synthetic-private-data"}`))}, nil
		})}}
		session := &appleAuthSession{Endpoints: appleAuthEndpointsForHost("www.icloud.com.cn")}
		for _, err := range []error{
			client.validateTrustedDeviceCode(t.Context(), session, "123456"),
			client.validatePhoneSecurityCode(t.Context(), session, "123456", nil),
		} {
			status, message, retry := LoginErrorResponse(err)
			if err == nil || status != tc.status || retry != tc.retry || !strings.Contains(message, tc.hint) || strings.Contains(message, "synthetic-private-data") {
				t.Errorf("验证返回 %d，得到 %d %q retry=%v", tc.upstream, status, message, retry)
			}
		}
	}
}
