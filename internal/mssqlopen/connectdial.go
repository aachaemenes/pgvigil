package mssqlopen

import (
	"context"
	"net"
	"sync"
	"time"
)

// connectDialer is Open's network dialer. go-mssqldb v1.11.2 bounds only its dial by the context (tds.go
// L1199-1212): the pre-login and login replies are read with no deadline unless the string sets 'connection timeout'
// (msdsn/conn_str.go L478-487, none by default), and database/sql's db.Conn does not watch the context while the
// driver connects - so a server that takes the connection and never answers held an Open's connect for good.
// guarded.Connect hands the connect's own deadline down in its
// context (withHold); every connection this dialer makes for that connect carries it from its dial on, a later
// deadline the driver sets (the string's 'connection timeout', the SQL Server Browser's read) held to it, until the
// connect returns and the hold is lifted - so a connection the pool keeps carries no deadline of a connect long done.
// A connect whose context has no deadline is as before. The keep-alive is the driver's own (the string's keepAlive,
// else 30 s: go-mssqldb mssql.go L39-45). The collector's dialer (OpenDialer) keeps its own deadline and reads no hold.
type connectDialer struct{ keepAlive time.Duration }

type holdKey struct{}

// connectHold is one connect's deadline over the connections made for it.
type connectHold struct {
	mu    sync.Mutex
	until time.Time
	done  bool
	conns []net.Conn
}

// withHold is ctx carrying a hold of its own deadline for one connect, and that hold (nil: ctx has no deadline).
func withHold(ctx context.Context) (context.Context, *connectHold) {
	until, ok := ctx.Deadline()
	if !ok {
		return ctx, nil
	}
	h := &connectHold{until: until}
	return context.WithValue(ctx, holdKey{}, h), h
}

func (d connectDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{KeepAlive: d.keepAlive}).DialContext(ctx, network, addr)
	h, _ := ctx.Value(holdKey{}).(*connectHold)
	if err != nil || h == nil {
		return c, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done {
		return c, nil
	}
	if err := c.SetDeadline(h.until); err != nil {
		_ = c.Close()
		return nil, err
	}
	h.conns = append(h.conns, c)
	return &heldConn{Conn: c, h: h}, nil
}

// lift ends the hold: the deadline is taken off every connection it made, and a deadline set later stands as set.
func (h *connectHold) lift() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.done = true
	for _, c := range h.conns {
		_ = c.SetDeadline(time.Time{})
	}
	h.conns = nil
}

// clamp is t held to the connect's deadline while the hold stands.
func (h *connectHold) clamp(t time.Time) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done || !t.IsZero() && t.Before(h.until) {
		return t
	}
	return h.until
}

// heldConn is a connection made under a hold: its deadlines are held to the connect's while the hold stands.
type heldConn struct {
	net.Conn
	h *connectHold
}

func (c *heldConn) SetDeadline(t time.Time) error      { return c.Conn.SetDeadline(c.h.clamp(t)) }
func (c *heldConn) SetReadDeadline(t time.Time) error  { return c.Conn.SetReadDeadline(c.h.clamp(t)) }
func (c *heldConn) SetWriteDeadline(t time.Time) error { return c.Conn.SetWriteDeadline(c.h.clamp(t)) }
