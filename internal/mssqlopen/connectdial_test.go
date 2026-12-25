package mssqlopen

import (
	"context"
	"net"
	"testing"
	"time"
)

// A connection made under a connect's hold carries the hold's deadline only until the connect returns: after the lift
// a read waits as long as the caller lets it - a custom report or a Community tool runs on the connection under a
// longer budget than its connect's. A local listener writes one byte 300 ms after the accept; the connection is dialled
// under a hold of 100 ms, the hold's deadline passes, the hold is lifted, and the read, with no deadline of its own,
// gets the byte.
func TestConnectHoldLifts(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		// the byte comes after the hold's deadline and after the lift: only a deadline still standing on the
		// connection can fail the read, never a slow dial on a loaded machine (the hold is a whole second)
		time.Sleep(2 * time.Second)
		_, _ = c.Write([]byte{1})
		time.Sleep(2 * time.Second)
		_ = c.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	hctx, h := withHold(ctx)
	if h == nil {
		t.Fatal("no hold for a context with a deadline")
	}
	c, err := connectDialer{keepAlive: 30 * time.Second}.DialContext(hctx, "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	time.Sleep(1500 * time.Millisecond) // past the hold's deadline
	h.lift()
	b := make([]byte, 1)
	if n, err := c.Read(b); err != nil || n != 1 {
		t.Errorf("the read after the lift: %d bytes, %v (the hold's deadline still stands on the connection)", n, err)
	}
}

// While the hold stands a deadline the driver sets is held to the connect's: a later one and none (zero) both come back
// as the hold's, an earlier one stands; after the lift every deadline stands as set, none too.
func TestConnectHoldClamp(t *testing.T) {
	until := time.Now().Add(time.Second)
	h := &connectHold{until: until}
	if got := h.clamp(until.Add(time.Hour)); !got.Equal(until) {
		t.Errorf("a later deadline under the hold: %v, want the hold's %v", got, until)
	}
	if got := h.clamp(time.Time{}); !got.Equal(until) {
		t.Errorf("no deadline under the hold: %v, want the hold's %v", got, until)
	}
	early := until.Add(-500 * time.Millisecond)
	if got := h.clamp(early); !got.Equal(early) {
		t.Errorf("an earlier deadline under the hold: %v, want it as set %v", got, early)
	}
	h.lift()
	later := until.Add(time.Hour)
	if got := h.clamp(later); !got.Equal(later) {
		t.Errorf("a later deadline after the lift: %v, want it as set %v", got, later)
	}
	if got := h.clamp(time.Time{}); !got.IsZero() {
		t.Errorf("no deadline after the lift: %v, want none", got)
	}
}
