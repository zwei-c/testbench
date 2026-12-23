package rdp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// DialFunc dials the remote TCP endpoint for a forwarded connection (for example via SSH bastion.Dial).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type forwardedConnPair struct {
	local  net.Conn
	remote net.Conn
}

// LocalForwarder accepts local TCP connections on loopback (127.0.0.1 by default)
// and tunnels each connection through DialFunc to a remote target address.
type LocalForwarder struct {
	listener   net.Listener
	localHost  string
	localPort  int
	remoteAddr string
	dial       DialFunc
	timeout    time.Duration
	onClose    func()
	logger     *slog.Logger

	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once

	mu    sync.Mutex
	conns map[*forwardedConnPair]struct{}
	wg    sync.WaitGroup
}

// NewLocalForwarder binds a local loopback listener and forwards accepted connections through dial.
func NewLocalForwarder(
	remoteAddr string,
	dial DialFunc,
	dialTimeout time.Duration,
	onClose func(),
	logger *slog.Logger,
) (*LocalForwarder, error) {
	if dial == nil {
		return nil, errors.New("forwarder dial function is required")
	}
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}

	ln, host, err := listenLoopback()
	if err != nil {
		return nil, err
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, fmt.Errorf("unexpected listener address %T", ln.Addr())
	}

	ctx, cancel := context.WithCancel(context.Background())
	f := &LocalForwarder{
		listener:   ln,
		localHost:  host,
		localPort:  tcpAddr.Port,
		remoteAddr: remoteAddr,
		dial:       dial,
		timeout:    dialTimeout,
		onClose:    onClose,
		logger:     logger,
		ctx:        ctx,
		cancel:     cancel,
		conns:      make(map[*forwardedConnPair]struct{}),
	}

	f.wg.Add(1)
	go f.acceptLoop()
	return f, nil
}

func listenLoopback() (net.Listener, string, error) {
	host := "127.0.0.1"
	if envIP := strings.TrimSpace(os.Getenv("TESTBENCH_RDP_LOOPBACK_IP")); envIP != "" {
		ip := net.ParseIP(envIP)
		if ip == nil || !ip.IsLoopback() {
			return nil, "", fmt.Errorf("TESTBENCH_RDP_LOOPBACK_IP %q must be a valid loopback IP", envIP)
		}
		host = ip.String()
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, "", fmt.Errorf("listen local forwarder (%s): %w", host, err)
	}
	return ln, host, nil
}

// LocalHost returns the bound loopback IP (127.0.0.1 by default).
func (f *LocalForwarder) LocalHost() string {
	return f.localHost
}

// LocalPort returns the bound ephemeral TCP port.
func (f *LocalForwarder) LocalPort() int {
	return f.localPort
}

// LocalAddr returns host:port of the forwarder listener.
func (f *LocalForwarder) LocalAddr() string {
	return net.JoinHostPort(f.localHost, fmt.Sprintf("%d", f.localPort))
}

// Close stops accepting new connections, tears down active forwarded streams, and runs onClose.
func (f *LocalForwarder) Close() error {
	var err error
	f.closeOnce.Do(func() {
		f.cancel()
		err = f.listener.Close()

		f.mu.Lock()
		pairs := make([]*forwardedConnPair, 0, len(f.conns))
		for p := range f.conns {
			pairs = append(pairs, p)
		}
		f.mu.Unlock()

		for _, p := range pairs {
			if p.local != nil {
				_ = p.local.Close()
			}
			if p.remote != nil {
				_ = p.remote.Close()
			}
		}

		f.wg.Wait()

		if f.onClose != nil {
			f.onClose()
		}
	})
	return err
}

func (f *LocalForwarder) acceptLoop() {
	defer f.wg.Done()
	for {
		localConn, err := f.listener.Accept()
		if err != nil {
			if f.ctx.Err() == nil && f.logger != nil {
				f.logger.Debug("rdp forwarder accept stopped", "addr", f.LocalAddr(), "err", err)
			}
			return
		}

		f.wg.Add(1)
		go f.handleConn(localConn)
	}
}

func (f *LocalForwarder) handleConn(localConn net.Conn) {
	defer f.wg.Done()

	dialStart := time.Now()
	dialCtx, cancel := context.WithTimeout(f.ctx, f.timeout)
	remoteConn, err := f.dial(dialCtx, "tcp", f.remoteAddr)
	cancel()
	if err != nil {
		if f.logger != nil && f.ctx.Err() == nil {
			f.logger.Warn("rdp forwarder tunnel dial failed", "local", f.LocalAddr(), "remote", f.remoteAddr, "err", err)
		}
		_ = localConn.Close()
		return
	}
	if f.logger != nil && f.ctx.Err() == nil {
		f.logger.Info("rdp forwarder tunnel dial finished", "local", f.LocalAddr(), "remote", f.remoteAddr, "elapsed_ms", time.Since(dialStart).Milliseconds())
	}

	if f.ctx.Err() != nil {
		_ = localConn.Close()
		_ = remoteConn.Close()
		return
	}

	pair := &forwardedConnPair{local: localConn, remote: remoteConn}
	f.mu.Lock()
	if f.ctx.Err() != nil {
		f.mu.Unlock()
		_ = localConn.Close()
		_ = remoteConn.Close()
		return
	}
	f.conns[pair] = struct{}{}
	f.mu.Unlock()

	var pumpWg sync.WaitGroup
	defer func() {
		f.mu.Lock()
		delete(f.conns, pair)
		f.mu.Unlock()
		_ = localConn.Close()
		_ = remoteConn.Close()
		pumpWg.Wait()
	}()

	done := make(chan struct{}, 2)
	pump := func(dst, src net.Conn) {
		defer pumpWg.Done()
		_, _ = io.Copy(dst, src)
		closeWrite(dst)
		done <- struct{}{}
	}
	pumpWg.Add(2)
	go pump(remoteConn, localConn)
	go pump(localConn, remoteConn)

	select {
	case <-done:
		// Wait briefly for the reverse direction, then close both to avoid wedged half-open sockets.
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		case <-f.ctx.Done():
		}
	case <-f.ctx.Done():
	}
}

type writeCloser interface {
	CloseWrite() error
}

func closeWrite(c net.Conn) {
	if wc, ok := c.(writeCloser); ok {
		_ = wc.CloseWrite()
	}
}
