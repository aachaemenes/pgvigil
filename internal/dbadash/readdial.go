package dbadash

import (
	"context"
	"net"
	"time"
)

// readDialer is the read's SQL Server dialer. go-mssqldb v1.11.2 bounds only its dial by the context (tds.go
// L1199-1212): the pre-login and login replies are read with no deadline unless the string sets 'connection timeout'
// (msdsn/conn_str.go L478-487, none by default), and database/sql's db.Conn does not watch the context while the driver
// connects - so a server that takes the connection and never answers held the read for good. Every connection it makes carries the read's own deadline from its dial on, and a
// later deadline the driver sets (the string's 'connection timeout', the SQL Server Browser's read) is held to it. The
// keep-alive is the driver's own (the string's keepAlive, else 30 s, mssql.go L39-45).
type readDialer struct {
	until     time.Time
	keepAlive time.Duration
}

func (d readDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{KeepAlive: d.keepAlive, Deadline: d.until}).DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if err := c.SetDeadline(d.until); err != nil {
		_ = c.Close()
		return nil, err
	}
	return untilConn{Conn: c, until: d.until}, nil
}

// untilConn holds every deadline set on it to the read's.
type untilConn struct {
	net.Conn
	until time.Time
}

func (c untilConn) clamp(t time.Time) time.Time {
	if t.IsZero() || t.After(c.until) {
		return c.until
	}
	return t
}

func (c untilConn) SetDeadline(t time.Time) error      { return c.Conn.SetDeadline(c.clamp(t)) }
func (c untilConn) SetReadDeadline(t time.Time) error  { return c.Conn.SetReadDeadline(c.clamp(t)) }
func (c untilConn) SetWriteDeadline(t time.Time) error { return c.Conn.SetWriteDeadline(c.clamp(t)) }
