package protocol

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 在启动后台任务前配置一次。未启用时客户端的 Transport 为 nil，沿用 Go 默认行为。
var sharedAppleTransport http.RoundTripper

func ConfigureICloudDNS(resolvers []url.URL) {
	if len(resolvers) == 0 {
		sharedAppleTransport = nil
		return
	}
	sharedAppleTransport = newAppleTransport(http.DefaultTransport.(*http.Transport), resolvers)
}

type appleTransport struct {
	base, direct *http.Transport
	resolvers    []url.URL
	mu           sync.Mutex
	routes       map[string]iCloudRoute
}

type iCloudRoute struct {
	addr    string
	expires time.Time
}

func newAppleTransport(base *http.Transport, resolvers []url.URL) *appleTransport {
	t := &appleTransport{base: base, direct: base.Clone(), resolvers: resolvers, routes: make(map[string]iCloudRoute)}
	t.direct.Proxy = nil
	if t.direct.TLSClientConfig == nil {
		t.direct.TLSClientConfig = &tls.Config{}
	}
	t.direct.DialTLSContext = t.dialTLS
	return t
}

func (t *appleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".icloud.com.cn") {
		return t.base.RoundTrip(req)
	}
	if t.base.Proxy != nil {
		if proxy, err := t.base.Proxy(req); proxy != nil || err != nil {
			return t.base.RoundTrip(req)
		}
	}
	return t.direct.RoundTrip(req)
}

// 只竞争 TLS 连接，交给 HTTP 的始终只有一条。所有地址都用原域名校验证书。
func (t *appleTransport) dialTLS(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	cfg := t.direct.TLSClientConfig.Clone()
	cfg.ServerName = host
	dial := func(target string) (net.Conn, error) {
		dialCtx := ctx
		if target != addr {
			var stop context.CancelFunc
			dialCtx, stop = context.WithTimeout(ctx, 3*time.Second)
			defer stop()
		}
		raw, err := t.direct.DialContext(dialCtx, network, target)
		if err != nil {
			return nil, err
		}
		conn := tls.Client(raw, cfg)
		if err := conn.HandshakeContext(dialCtx); err != nil {
			raw.Close()
			return nil, err
		}
		return conn, nil
	}

	t.mu.Lock()
	cached := t.routes[host]
	t.mu.Unlock()
	seen := make(map[string]bool)
	if time.Now().Before(cached.expires) {
		if conn, err := dial(cached.addr); err == nil {
			return conn, nil
		}
		seen[cached.addr] = true
		t.mu.Lock()
		delete(t.routes, host)
		t.mu.Unlock()
	}

	type result struct {
		route iCloudRoute
		conn  net.Conn
		err   error
	}
	results := make(chan result)
	start := func(route iCloudRoute) {
		go func() {
			conn, err := dial(route.addr)
			select {
			case results <- result{route, conn, err}:
			case <-ctx.Done():
				if conn != nil {
					conn.Close()
				}
			}
		}()
	}

	// 3 秒只是启动备用解析的门槛，系统线路仍可在总时限内胜出。
	start(iCloudRoute{addr: addr})
	var primaryErr error
	select {
	case r := <-results:
		var timeout net.Error
		if !errors.As(r.err, &timeout) || !timeout.Timeout() {
			return r.conn, r.err
		}
		primaryErr = r.err
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	pending := len(t.resolvers)
	answers := make(chan []iCloudRoute, pending)
	for _, resolver := range t.resolvers {
		go func() { answers <- t.lookup(ctx, resolver, host) }()
	}

	// 每组轮流取一个地址，避免一组慢地址耗尽其他线路的时间。
	var groups [][]iCloudRoute
	active := 0
	for primaryErr == nil || pending > 0 || active > 0 || len(groups) > 0 {
		for active < 2 && len(groups) > 0 {
			group := groups[0]
			groups = groups[1:]
			if len(group) > 1 {
				groups = append(groups, group[1:])
			}
			start(group[0])
			active++
		}
		select {
		case routes := <-answers:
			pending--
			fresh := routes[:0]
			for _, route := range routes {
				if !seen[route.addr] {
					seen[route.addr] = true
					fresh = append(fresh, route)
				}
			}
			if len(fresh) > 0 {
				groups = append(groups, fresh)
			}
		case r := <-results:
			if r.route.addr == addr {
				if r.err == nil {
					return r.conn, nil
				}
				primaryErr = r.err
				continue
			}
			active--
			if r.err == nil {
				t.mu.Lock()
				t.routes[host] = r.route
				t.mu.Unlock()
				slog.Info("iCloud 已切换连接地址", "host", host, "addr", r.route.addr)
				return r.conn, nil
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, primaryErr
}

func (t *appleTransport) lookup(ctx context.Context, resolver url.URL, host string) []iCloudRoute {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	q := resolver.Query()
	q.Set("name", host)
	q.Set("type", "A")
	resolver.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolver.String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var data struct {
		Status int
		Answer []struct {
			Type int
			Data string
			TTL  uint32
		}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&data) != nil || data.Status != 0 {
		return nil
	}
	var routes []iCloudRoute
	for _, a := range data.Answer {
		ip, err := netip.ParseAddr(a.Data)
		if a.Type != 1 || err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			continue
		}
		routes = append(routes, iCloudRoute{addr: a.Data + ":443", expires: time.Now().Add(time.Duration(a.TTL) * time.Second)})
	}
	return routes
}
