package protocol

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestICloudDNSDefault(t *testing.T) {
	for _, c := range []*http.Client{NewAppleAuthClient().httpClient, NewICloudClient().client, NewICloudSessionValidator().httpClient} {
		if c.Transport != nil {
			t.Fatal("未配置备用解析时应使用默认传输")
		}
	}
}

func TestAppleTransportScope(t *testing.T) {
	standard := errors.New("默认连接")
	regional := errors.New("中国区直连")
	for _, proxy := range []*url.URL{nil, {Scheme: "http", Host: "proxy.example:8080"}} {
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.Proxy = http.ProxyURL(proxy)
		base.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, standard }
		tr := newAppleTransport(base, []url.URL{{Scheme: "https", Host: "dns.example"}})
		tr.direct.DialTLSContext = func(context.Context, string, string) (net.Conn, error) { return nil, regional }
		china := regional
		if proxy != nil {
			china = standard
		}
		for raw, want := range map[string]error{
			"https://setup.icloud.com.cn/setup/ws/1/validate": china,
			"https://p1-mailws.icloud.com.cn:443/":            china,
			"https://setup.icloud.com/":                       standard,
			"https://appleid.apple.com/":                      standard,
			"https://setup.icloud.com.cn.other.example/":      standard,
			"https://noticloud.com.cn/":                       standard,
			"https://setup.icloud.com.cn:8443/":               standard,
			"http://setup.icloud.com.cn/":                     standard,
		} {
			req, err := http.NewRequest(http.MethodGet, raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tr.RoundTrip(req); !errors.Is(err, want) {
				t.Fatalf("代理 %v，%s 使用了 %v，预期 %v", proxy, raw, err, want)
			}
		}
	}
}

func TestICloudTLSFallback(t *testing.T) {
	var primary, queries, requests, attemptsA, attemptsB atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/resolve" {
			n := queries.Add(1)
			q := r.URL.Query()
			if q.Get("name") != "setup.example.com" || q.Get("type") != "A" || q.Get("region") == "" || len(q) != 3 {
				t.Error("DNS 查询参数不符合预期")
			}
			if r.Method != "GET" || r.ContentLength != 0 || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Error("DNS 请求带有业务数据")
			}
			// 第一份结果不可用，另一份还包含重复地址和一个可用地址。
			if n%2 == 1 {
				io.WriteString(w, `{"Status":0,"Answer":[{"type":1,"data":"192.0.2.1","TTL":120},{"type":1,"data":"192.0.2.2","TTL":120}]}`)
				return
			}
			io.WriteString(w, `{"Status":0,"Answer":[
				{"type":5,"data":"alias.example.com."},
				{"type":1,"data":"127.0.0.1","TTL":60},
				{"type":1,"data":"192.0.2.1","TTL":120},
				{"type":1,"data":"192.0.2.2","TTL":120},
				{"type":1,"data":"192.0.2.3","TTL":120}
			]}`)
			return
		}
		requests.Add(1)
		if r.Host != "setup.example.com" || r.TLS.ServerName != r.Host || r.Method != http.MethodPost {
			t.Errorf("切换地址后请求身份改变: %s %s %s", r.Host, r.TLS.ServerName, r.Method)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	resolver, _ := url.Parse(server.URL + "/resolve?region=one")
	other := *resolver
	other.RawQuery = "region=two"
	tr := newAppleTransport(server.Client().Transport.(*http.Transport), []url.URL{*resolver, other})
	tr.direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch addr {
		case "setup.example.com:443":
			primary.Add(1)
			// TCP 已连接，但 TLS 握手在写入时超时。
			client, peer := net.Pipe()
			t.Cleanup(func() { peer.Close() })
			client.SetDeadline(time.Now())
			return client, nil
		case "192.0.2.1:443":
			attemptsA.Add(1)
		case "192.0.2.2:443":
			attemptsB.Add(1)
		case "192.0.2.3:443":
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		default:
			t.Errorf("意外连接 %s", addr)
		}
		return nil, context.DeadlineExceeded
	}

	client := http.Client{Transport: tr.direct, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	req, _ := http.NewRequest("POST", "https://setup.example.com/create?secret=test", strings.NewReader("{}"))
	req.Header.Set("Cookie", "session=synthetic")
	req.Header.Set("Authorization", "Bearer synthetic")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 || requests.Load() != 1 {
		t.Fatal("HTTP 失败后重放了 POST", requests.Load())
	}
	if attemptsA.Load() != 1 || attemptsB.Load() != 1 {
		t.Fatal("重复尝试相同的备用地址")
	}

	// TTL 只决定新连接的选址，已有的 HTTP/2 连接可以继续复用。
	connect := func() {
		t.Helper()
		conn, err := tr.direct.DialTLSContext(t.Context(), "tcp", "setup.example.com:443")
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	connect()
	if primary.Load() != 1 || queries.Load() != 2 {
		t.Fatal("未复用缓存地址")
	}
	route := tr.routes["setup.example.com"]
	if left := time.Until(route.expires); left <= 0 || left > 120*time.Second {
		t.Errorf("缓存未遵守 TTL: %v", left)
	}
	route.expires = time.Now()
	tr.routes["setup.example.com"] = route
	connect()
	if primary.Load() != 2 || queries.Load() != 4 {
		t.Fatal("路由过期后未重新选择线路")
	}
}

func TestICloudSlowDirectSurvivesDNSFailure(t *testing.T) {
	queried := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		close(queried)
	}))
	defer server.Close()
	resolver, _ := url.Parse(server.URL)
	tr := newAppleTransport(server.Client().Transport.(*http.Transport), []url.URL{*resolver})
	tr.direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-queried:
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}
	}
	conn, err := tr.dialTLS(t.Context(), "tcp", "setup.example.com:443")
	if err != nil {
		t.Fatal("备用解析失败不应中断原连接", err)
	}
	conn.Close()
}

func TestICloudNoFallbackOnNonTimeout(t *testing.T) {
	var queries atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	resolver, _ := url.Parse(server.URL)
	tr := newAppleTransport(server.Client().Transport.(*http.Transport), []url.URL{*resolver})
	tr.direct.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	_, err := tr.dialTLS(t.Context(), "tcp", "setup.icloud.com.cn:443")
	var invalid *tls.CertificateVerificationError
	if !errors.As(err, &invalid) {
		t.Fatalf("错误域名证书未被拒绝: %v", err)
	}
	for _, failure := range []error{&net.DNSError{IsNotFound: true}, io.EOF, errors.New("connection refused")} {
		tr.direct.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, failure }
		if _, err := tr.dialTLS(t.Context(), "tcp", "setup.example.com:443"); !errors.Is(err, failure) {
			t.Fatal("应保留原始错误", err)
		}
	}
	if queries.Load() != 0 {
		t.Fatal("非超时错误不应触发备用查询")
	}
}
