package logparse

import (
	"strings"
	"testing"
)

// TestBacktraceJoinsItsEntry: the server writes a BACKTRACE line between LOCATION and STATEMENT (elog.c,
// send_message_to_server_log) when backtrace_functions names the failing function. The line and its tab-led frames
// belong to the ERROR entry: its detail is the same as the entry's without them, and the STATEMENT after them stays.
func TestBacktraceJoinsItsEntry(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("BACKTRACE: red - "+f, a...) }
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):app@orders:[5001]:"
	head := pre + "ERROR:  division by zero\n" + pre + "CONTEXT:  PL/pgSQL function f() line 3 at RETURN\n"
	tail := pre + "STATEMENT:  SELECT f()\n"
	bt := pre + "BACKTRACE:  \n\tpostgres: app orders SELECT(int4div+0x2a) [0x55d1]\n\tpostgres: app orders SELECT(ExecInterpExpr+0x1c) [0x55d2]\n"
	without, err := Parse(strings.NewReader(head + tail))
	if err != nil {
		t.Fatal(err)
	}
	with, err := Parse(strings.NewReader(head + bt + tail))
	if err != nil {
		t.Fatal(err)
	}
	if len(without) != 1 || len(with) != 1 {
		red("%d events without the backtrace and %d with it, want 1 and 1", len(without), len(with))
		return
	}
	if with[0].Detail != without[0].Detail {
		red("the detail with a backtrace %q, want %q", with[0].Detail, without[0].Detail)
	}
	if with[0].Statement != "SELECT f()" || without[0].Statement != "SELECT f()" {
		red("the statement with a backtrace %q (without %q), want %q", with[0].Statement, without[0].Statement, "SELECT f()")
	}
}
