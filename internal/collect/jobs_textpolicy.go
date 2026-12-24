package collect

import "github.com/aachaemenes/pgvigil/internal/config"

// The words a job's script carries for a command the instance's query_text setting does not store whole (D2 and F7
// of the personal data mask), each a comment line of the script; the command's own field is then NULL, or its shape.
const (
	JobCommandNotStoredNone = "the command is not stored: this instance's query_text setting is none"
	JobCommandNotStoredStep = "the command is not stored: under the query_text setting normalized a step that is not SQL keeps no command"
	JobCommandShape         = "the command below is its shape: under the query_text setting normalized its literals and numbers are not stored"
	JobCommandNoneRead      = "no command was read: the server holds none for it"
)

// JobStepCommand is a job's or a step's command as the instance's query_text setting stores it (D2 and F7 of the
// personal data mask), the one rule of both engines' job readers: under full (and an unknown or empty setting) as read;
// under normalized a SQL command's shape by its own engine's normalizer, and no command of a step that is not SQL (a
// command line can carry a password or a person's data in a form no SQL normalizer reads); under none no command.
// kept false = the command is stored NULL.
func JobStepCommand(mode, engine string, isSQL bool, cmd string) (string, bool) {
	switch mode {
	case "none":
		return "", false
	case "normalized":
		if !isSQL {
			return "", false
		}
		return normalizeSQLFor(engine, cmd), true
	}
	return cmd, true
}

// JobCommandWords is the comment line a job's script carries before a command the setting cuts (both engines'
// scripts): its words for a command not stored (nil) - under normalized a SQL command is never cut, so a SQL one that
// is nil was never read (NULL at the server), and says so - its shape's words under normalized, nothing under full.
func JobCommandWords(mode string, isSQL bool, cmd any) string {
	switch {
	case mode == "none":
		return "-- " + JobCommandNotStoredNone + "\n"
	case mode != "normalized":
		return ""
	case cmd == nil && isSQL:
		return "-- " + JobCommandNoneRead + "\n"
	case cmd == nil:
		return "-- " + JobCommandNotStoredStep + "\n"
	}
	return "-- " + JobCommandShape + "\n"
}

// applyJobTextPolicy applies an instance's query-text policy to PostgreSQL's job commands: pg_cron's command (a job's
// and a run's: statement text, always SQL) and each pgAgent step's command in a job's definition (an SQL step's is
// statement text, a batch step's a command line), by JobStepCommand. RunOnce runs it after the command exclusions are
// matched against the command as read (matchJobCommands: their result stays as matched) and after applyTextPolicy;
// it touches only rows that name pg_cron or pgAgent as their scheduler, so a row elsewhere whose 'command' is a SET
// verb (sessionsets) keeps it. A job row's script is made again from the cut row, the words in a cut command's place.
// A run's return_message is jobText's (B2). Name, schedule, owner, outcome and a step's kind stay under every setting.
func applyJobTextPolicy(rows []Row, mode string) {
	// every job row of the two schedulers carries the setting its command was kept under, full included (0741 4d)
	for _, r := range rows {
		if s := r["scheduler"]; r["kind"] == "job" && (s == "pg_cron" || s == "pgagent") {
			r["text_setting"] = JobTextSetting(mode)
		}
	}
	if mode != "normalized" && mode != "none" {
		return
	}
	for _, r := range rows {
		kind, _ := r["kind"].(string)
		if kind != "job" && kind != "run" {
			continue
		}
		switch r["scheduler"] {
		case "pg_cron":
			if c, ok := r["command"].(string); ok {
				r["command"] = jobCommandValue(JobStepCommand(mode, config.EnginePostgres, true, c))
			}
		case "pgagent":
			def, _ := r["definition"].(map[string]any)
			steps, _ := def["steps"].(map[string]any)
			for _, s := range steps {
				st, _ := s.(map[string]any)
				if c, ok := st["command"].(string); ok {
					st["command"] = jobCommandValue(JobStepCommand(mode, config.EnginePostgres, textOf(st["kind"]) == "SQL", c))
				}
			}
		default:
			continue
		}
		if _, has := r["script"]; has && kind == "job" {
			r["script"] = jobScript(r, mode)
		}
	}
}

// JobTextSetting is the setting a job row is marked with: the query_text setting its read kept the command under, an
// empty or unknown one read as full, as the policy reads it. Both engines' job rows carry it (text_setting), and the
// repository keeps it with each job version (0741 4d), so the version track and the diff grid compare a command only
// where both sides kept it under one setting that keeps it.
func JobTextSetting(mode string) string {
	if mode == "normalized" || mode == "none" {
		return mode
	}
	return "full"
}

// jobCommandValue is JobStepCommand's result as a row's value: the text, or nil for a command not stored.
func jobCommandValue(s string, kept bool) any {
	if !kept {
		return nil
	}
	return s
}
