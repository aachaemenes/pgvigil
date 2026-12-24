package mssql

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
)

// TestStepCommandByPolicy (F7 and D2 of the personal data mask): a SQL Server step's command by the instance's
// query_text setting, cut where the steps are read and before the job's script is made - under full (and an empty
// setting) as read; under normalized a T-SQL step's shape and no command of a step of another subsystem (CmdExec,
// PowerShell, SSIS); under none no command. A command that is not stored is NULL, and the script carries pgvigil's
// words in its place.
func TestStepCommandByPolicy(t *testing.T) {
	const plant = "ann.lee@example.com"
	tsql := "DELETE FROM dbo.customers WHERE email = N'" + plant + "' AND id = 4242"
	mk := func() []collect.Row {
		return []collect.Row{
			{"kind": "step", "job_id": "J1", "step_id": int64(1), "step_name": "purge", "subsystem": "TSQL", "command": tsql},
			{"kind": "step", "job_id": "J1", "step_id": int64(2), "step_name": "copy", "subsystem": "CmdExec", "command": `robocopy D:\out \\files\` + plant + ` /MIR`},
			{"kind": "step", "job_id": "J1", "step_id": int64(3), "step_name": "mail", "subsystem": "PowerShell", "command": "Send-MailMessage -To '" + plant + "' -Subject x"},
			{"kind": "step", "job_id": "J1", "step_id": int64(4), "step_name": "load", "subsystem": "SSIS", "command": `/ISSERVER "\SSISDB\x\` + plant + `.dtsx"`},
		}
	}
	job := collect.Row{"kind": "job", "job_id": "J1", "name": "nightly", "enabled": int64(1)}
	asRead := agentScript(job, mk(), nil, "full")
	for _, mode := range []string{"full", ""} {
		steps := mk()
		cutStepCommands(steps, mode)
		if !reflect.DeepEqual(steps, mk()) || agentScript(job, steps, nil, mode) != asRead {
			t.Errorf("STEPCMD: red - %q changed a step or the script: %v", mode, steps)
		}
	}
	steps := mk()
	cutStepCommands(steps, "normalized")
	if c, _ := steps[0]["command"].(string); c != collect.NormalizeSQL("sqlserver", tsql) || strings.Contains(c, plant) {
		t.Errorf("STEPCMD: red - normalized, the T-SQL step's command is %q, want its shape %q", c, collect.NormalizeSQL("sqlserver", tsql))
	}
	for _, st := range steps[1:] {
		if c, has := st["command"]; c != nil || !has {
			t.Errorf("STEPCMD: red - normalized, the %v step's command is %v (kept: %v), want NULL", st["subsystem"], c, has)
		}
	}
	s := agentScript(job, steps, nil, "normalized")
	if strings.Contains(s, plant) || strings.Count(s, "-- "+collect.JobCommandNotStoredStep+"\n") != 3 || strings.Count(s, "-- "+collect.JobCommandShape+"\n") != 1 {
		t.Errorf("STEPCMD: red - normalized, the script: no command read, the shape's words once and the step words three times:\n%s", s)
	}
	steps = mk()
	cutStepCommands(steps, "none")
	for _, st := range steps {
		if c, has := st["command"]; c != nil || !has {
			t.Errorf("STEPCMD: red - none, the %v step's command is %v (kept: %v), want NULL", st["subsystem"], c, has)
		}
	}
	s = agentScript(job, steps, nil, "none")
	if strings.Contains(s, plant) || strings.Count(s, "-- "+collect.JobCommandNotStoredNone+"\n") != 4 || strings.Contains(s, "@command = N''") {
		t.Errorf("STEPCMD: red - none, the script: no command, the words four times, never an empty command:\n%s", s)
	}
}

// TestStepCommandCutWhereReadReadsTheSource: the runner gives the jobs read the instance's setting (Info.QueryText),
// and RunFrom cuts the steps' commands before it makes the scripts. It reads the source text, not the code's run: a
// comment holding the same words would pass it (RunFrom needs a live server).
func TestStepCommandCutWhereReadReadsTheSource(t *testing.T) {
	m, err := os.ReadFile("mssql.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(m), "info.QueryText = in.QueryText") {
		t.Errorf("STEPCMD: red - the runner does not set Info.QueryText")
	}
	j, err := os.ReadFile("jobs.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(j)
	cut, script := strings.Index(src, "cutStepCommands(steps, info.QueryText)"), strings.Index(src, `j["script"], j["script_format"] = agentScript(`)
	if cut < 0 || script < cut {
		t.Errorf("STEPCMD: red - RunFrom's order: the cut at %d, the script at %d (want the cut first)", cut, script)
	}
}
