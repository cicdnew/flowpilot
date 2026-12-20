package localproxy

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"flowpilot/internal/models"

	xproxy "golang.org/x/net/proxy"
)

const (
	relayBufferSize     = 32 * 1024
	upstreamDialTimeout = 15 * time.Second
	handshakeTimeout    = 30 * time.Second
)

var relayBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, relayBufferSize)
		return &buf
	},
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func handleSOCKS5Client(client net.Conn, upstream models.ProxyConfig, localUsername, localPassword string) error {
	return handleSOCKS5ClientResolved(client, func(user, pass string) (models.ProxyConfig, bool, func()) {
		if localUsername != "" {
			userOK := subtle.ConstantTimeCompare([]byte(user), []byte(localUsername)) == 1
			passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(localPassword)) == 1
			if !userOK || !passOK {
				return models.ProxyConfig{}, false, nil
			}
		}
		return upstream, true, func() {}
	}, localUsername != "", nil)
}

type upstreamResolver func(user, pass string) (models.ProxyConfig, bool, func())

func handleSOCKS5ClientResolved(client net.Conn, resolve upstreamResolver, requireAuth bool, bytesRelayed *atomic.Int64) error {
	_ = client.SetDeadline(time.Now().Add(handshakeTimeout))
	user, pass, err := performSOCKS5HandshakeExtract(client, requireAuth)
	if err != nil {
		return err
	}
	upstream, ok, release := resolve(user, pass)
	if !ok {
		_, _ = client.Write([]byte{0x01, 0x01})
		return fmt.Errorf("invalid socks5 credentials")
	}
	if release != nil {
		defer release()
	}
	if requireAuth {
		if _, err := client.Write([]byte{0x01, 0x00}); err != nil {
			return err
		}
	}

	target, err := readSOCKS5ConnectRequest(client)
	if err != nil {
		return err
	}
	upstreamConn, err := dialViaUpstream(client.RemoteAddr().String(), upstream, target)
	if err != nil {
		_, _ = client.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return err
	}
	defer upstreamConn.Close()
	_ = client.SetDeadline(time.Time{})
	if _, err := client.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}

	relayBidirectional(client, upstreamConn, bytesRelayed)
	return nil
}

func relayBidirectional(a, b net.Conn, counter *atomic.Int64) {
	var wg sync.WaitGroup
	wg.Add(2)

	copyDir := func(dst, src net.Conn) {
		defer wg.Done()
		bufPtr := relayBufPool.Get().(*[]byte)
		defer relayBufPool.Put(bufPtr)
		n, _ := io.CopyBuffer(dst, src, *bufPtr)
		if counter != nil && n > 0 {
			counter.Add(n)
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}

	go copyDir(b, a)
	go copyDir(a, b)
	wg.Wait()
}

func performSOCKS5Handshake(conn net.Conn, username, password string) error {
	user, pass, err := performSOCKS5HandshakeExtract(conn, username != "")
	if err != nil {
		return err
	}
	if username != "" {
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(username)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(password)) == 1
		if !userOK || !passOK {
			_, _ = conn.Write([]byte{0x01, 0x01})
			return fmt.Errorf("invalid socks5 credentials")
		}
		_, err = conn.Write([]byte{0x01, 0x00})
		return err
	}
	return nil
}

func performSOCKS5HandshakeExtract(conn net.Conn, requireAuth bool) (string, string, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return "", "", fmt.Errorf("read socks5 header: %w", err)
	}
	if head[0] != 0x05 {
		return "", "", fmt.Errorf("unsupported socks version %d", head[0])
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", "", fmt.Errorf("read socks5 methods: %w", err)
	}
	method := byte(0xFF)
	for _, candidate := range methods {
		if requireAuth && candidate == 0x02 {
			method = 0x02
			break
		}
		if !requireAuth && candidate == 0x00 {
			method = 0x00
		}
	}
	if _, err := conn.Write([]byte{0x05, method}); err != nil {
		return "", "", err
	}
	if method == 0xFF {
		return "", "", fmt.Errorf("no acceptable socks5 auth method")
	}
	if method == 0x02 {
		return readSOCKS5UserPass(conn)
	}
	return "", "", nil
}

func readSOCKS5UserPass(conn net.Conn) (string, string, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return "", "", fmt.Errorf("read socks5 auth header: %w", err)
	}
	if head[0] != 0x01 {
		return "", "", fmt.Errorf("unsupported socks5 auth version %d", head[0])
	}
	userBytes := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, userBytes); err != nil {
		return "", "", fmt.Errorf("read socks5 auth username: %w", err)
	}
	passLen := make([]byte, 1)
	if _, err := io.ReadFull(conn, passLen); err != nil {
		return "", "", fmt.Errorf("read socks5 auth password length: %w", err)
	}
	passBytes := make([]byte, int(passLen[0]))
	if _, err := io.ReadFull(conn, passBytes); err != nil {
		return "", "", fmt.Errorf("read socks5 auth password: %w", err)
	}
	return string(userBytes), string(passBytes), nil
}

func authenticateSOCKS5UserPass(conn net.Conn, expectedUser, expectedPass string) error {
	user, pass, err := readSOCKS5UserPass(conn)
	if err != nil {
		return err
	}
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(expectedUser)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(expectedPass)) == 1
	if !userOK || !passOK {
		_, _ = conn.Write([]byte{0x01, 0x01})
		return fmt.Errorf("invalid socks5 credentials")
	}
	_, err = conn.Write([]byte{0x01, 0x00})
	return err
}

func readSOCKS5ConnectRequest(conn net.Conn) (string, error) {
	req := make([]byte, 4)
	if _, err := io.ReadFull(conn, req); err != nil {
		return "", fmt.Errorf("read socks5 request: %w", err)
	}
	if req[0] != 0x05 || req[1] != 0x01 {
		return "", fmt.Errorf("unsupported socks5 command")
	}
	var host string
	switch req[3] {
	case 0x01:
		addr := make([]byte, 4)
		if _, err := io.ReadFull(conn, addr); err != nil {
			return "", err
		}
		host = net.IP(addr).String()
	case 0x03:
		lenBuf := make([]byte, 1)
		if _, err := io.ReadFull(conn, lenBuf); err != nil {
			return "", err
		}
		addr := make([]byte, int(lenBuf[0]))
		if _, err := io.ReadFull(conn, addr); err != nil {
			return "", err
		}
		host = string(addr)
	case 0x04:
		addr := make([]byte, 16)
		if _, err := io.ReadFull(conn, addr); err != nil {
			return "", err
		}
		host = net.IP(addr).String()
	default:
		return "", fmt.Errorf("unsupported socks5 address type")
	}
	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBuf); err != nil {
		return "", err
	}
	port := int(portBuf[0])<<8 | int(portBuf[1])
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func dialViaUpstream(_ string, upstream models.ProxyConfig, target string) (net.Conn, error) {
	switch upstream.Protocol {
	case models.ProxySOCKS5, models.ProxySOCKS5H:
		var auth *xproxy.Auth
		if upstream.Username != "" {
			auth = &xproxy.Auth{User: upstream.Username, Password: upstream.Password}
		}
		baseDialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
		dialer, err := xproxy.SOCKS5("tcp", upstream.Server, auth, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("build upstream socks5 dialer: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), upstreamDialTimeout)
		defer cancel()
		var conn net.Conn
		if ctxDialer, ok := dialer.(xproxy.ContextDialer); ok {
			conn, err = ctxDialer.DialContext(ctx, "tcp", target)
		} else {
			conn, err = dialer.Dial("tcp", target)
		}
		if err != nil {
			return nil, fmt.Errorf("dial via upstream socks5: %w", err)
		}
		return conn, nil
	case models.ProxyHTTPS:
		return dialViaHTTPConnect(upstream, target, true)
	case models.ProxyHTTP, "":
		return dialViaHTTPConnect(upstream, target, false)
	default:
		return nil, fmt.Errorf("unsupported upstream proxy protocol: %s", upstream.Protocol)
	}
}

func dialViaHTTPConnect(upstream models.ProxyConfig, target string, useTLS bool) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), upstreamDialTimeout)
	defer cancel()

	var conn net.Conn
	var err error
	dialer := &net.Dialer{Timeout: upstreamDialTimeout, KeepAlive: 30 * time.Second}
	if useTLS {
		host, _, splitErr := net.SplitHostPort(upstream.Server)
		if splitErr != nil {
			host = upstream.Server
		}
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", upstream.Server)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", upstream.Server)
	}
	if err != nil {
		return nil, fmt.Errorf("dial upstream proxy: %w", err)
	}

	_ = conn.SetDeadline(time.Now().Add(upstreamDialTimeout))
	wrapped, err := sendHTTPConnectBuffered(conn, upstream, target)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return wrapped, nil
}

func sendHTTPConnectBuffered(conn net.Conn, upstream models.ProxyConfig, target string) (net.Conn, error) {
	builder := strings.Builder{}
	builder.WriteString("CONNECT ")
	builder.WriteString(target)
	builder.WriteString(" HTTP/1.1\r\nHost: ")
	builder.WriteString(target)
	builder.WriteString("\r\nProxy-Connection: Keep-Alive\r\n")
	if upstream.Username != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(upstream.Username + ":" + upstream.Password))
		builder.WriteString("Proxy-Authorization: Basic ")
		builder.WriteString(auth)
		builder.WriteString("\r\n")
	}
	builder.WriteString("\r\n")
	if _, err := io.WriteString(conn, builder.String()); err != nil {
		return nil, fmt.Errorf("write connect request: %w", err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, fmt.Errorf("read connect response: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream connect status: %s", resp.Status)
	}
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: reader}, nil
	}
	return conn, nil
}

func sendHTTPConnect(conn net.Conn, upstream models.ProxyConfig, target string) error {
	_, err := sendHTTPConnectBuffered(conn, upstream, target)
	return err
}
