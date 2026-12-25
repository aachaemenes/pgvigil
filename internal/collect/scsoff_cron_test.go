package collect

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestCronReadWithStandardConformingStringsOff: a pg_cron run's command and message through the collector's read
// (maskSQL on the command, cronMessageSQL on the message) read the same with standard_conforming_strings off as on: a
// command that names a password keeps no password and its run's message is withheld; a plain command's run keeps its
// message through the password mask.
func TestCronReadWithStandardConformingStringsOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	off, on := scsOffConns(ctx, t, "cron")
	const (
		cmd   = "SELECT app_sync('host=h password=pw-scs4-hunter2 port=5432')"
		plain = "SELECT app_refresh()"
		msg   = "ERROR:  could not connect: password=pw-scs4-hunter2 port=5432"
	)
	for _, leg := range []struct {
		name string
		conn *pgx.Conn
	}{{"off", off}, {"on", on}} {
		var got string
		r := scsRow{"command", cmd, "hunter2", "SELECT app_sync('host=h password=<masked> port=5432')"}
		err := leg.conn.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), cmd).Scan(&got)
		scsGrade(t, "SCSOFF "+leg.name+" cron "+r.name, r, got, err)
		for _, m := range []struct {
			cmd string
			r   scsRow
		}{
			{cmd, scsRow{"message beside a command that names a password", msg, "hunter2", "<masked>"}},
			{plain, scsRow{"message beside a plain command", msg, "hunter2", "ERROR:  could not connect: password=<masked> port=5432"}},
		} {
			got = ""
			err := leg.conn.QueryRow(ctx, `SELECT `+cronMessageSQL("$1::text", "$2::text"), m.cmd, m.r.text).Scan(&got)
			scsGrade(t, "SCSOFF "+leg.name+" cron "+m.r.name, m.r, got, err)
		}
	}
}
