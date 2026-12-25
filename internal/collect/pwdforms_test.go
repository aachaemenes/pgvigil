package collect

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// pwdURL is a URL with a user and a password made from its parts, so no literal URL of this file holds a password.
func pwdURL(scheme, user, pw, rest string) string {
	return scheme + "://" + user + ":" + pw + "@" + rest
}

// pwdForm is one text of the password mask's rows: the value it plants (empty for a guard that plants none) and the
// exact text the mask must give back.
type pwdForm struct{ name, text, secret, want string }

// pwdForms are the texts the password mask (maskSQL, run by the server, and its Go twin maskText) reads: the two
// controls the mask has always masked, five forms that carried a password past it in v0.3.0 and v0.3.1, and guards
// whose text the mask must leave as it stands or masks more than the value by design (each named so).
func pwdForms() []pwdForm {
	return append([]pwdForm{
		{"control: a quoted PASSWORD literal", `ALTER ROLE app PASSWORD 'Pw0quoted'`, "Pw0quoted", `ALTER ROLE app PASSWORD '<masked>'`},
		{"control: a password= pair", `SELECT dblink_connect('host=h password=Pw0pair dbname=d')`, "Pw0pair",
			`SELECT dblink_connect('host=h password=<masked> dbname=d')`},

		// form 1: a URL's password - the user's password runs to the last '@' of its line (a password may hold an '@'
		// or a space), so the mark ends at that '@'
		{"form 1: postgresql://", `SELECT dblink_exec('` + pwdURL("postgresql", "app", "Pw1url", "db.example/app") + `', 'SELECT 1')`, "Pw1url",
			`SELECT dblink_exec('` + pwdURL("postgresql", "app", "<masked>", "db.example/app") + `', 'SELECT 1')`},
		{"form 1: postgres:// with a port", `SELECT dblink_connect('` + pwdURL("postgres", "app", "Pw1urlb", "db.example:5432/app") + `')`, "Pw1urlb",
			`SELECT dblink_connect('` + pwdURL("postgres", "app", "<masked>", "db.example:5432/app") + `')`},
		{"form 1: a password that holds an @", `SELECT dblink_connect('` + pwdURL("postgresql", "app", "Pw1a@b", "db/app") + `')`, "Pw1a",
			`SELECT dblink_connect('` + pwdURL("postgresql", "app", "<masked>", "db/app") + `')`},
		{"form 1: a password that holds a space", `SELECT dblink_connect('` + pwdURL("postgresql", "app", "Pw1 sp", "db/app") + `')`, "Pw1 sp",
			`SELECT dblink_connect('` + pwdURL("postgresql", "app", "<masked>", "db/app") + `')`},
		{"form 1: an upper-case scheme", `SELECT dblink_connect('` + pwdURL("POSTGRESQL", "app", "Pw1up", "db/app") + `')`, "Pw1up",
			`SELECT dblink_connect('` + pwdURL("POSTGRESQL", "app", "<masked>", "db/app") + `')`},
		{"form 1: two URLs on one line (masked from the first password to the last '@')",
			`SELECT dblink_connect('` + pwdURL("postgresql", "a", "Pw1one", "h1/d") + `'), dblink_connect('` + pwdURL("postgresql", "b", "Pw1two", "h2/d") + `')`,
			"Pw1", `SELECT dblink_connect('` + pwdURL("postgresql", "a", "<masked>", "h2/d") + `')`},
		{"form 1, a guard: a URL with no password keeps its text", `SELECT dblink_connect('postgresql://app` + "@" + `db.example:5432/app')`, "",
			`SELECT dblink_connect('postgresql://app` + "@" + `db.example:5432/app')`},
		{"form 1, a named over-mask: a host and port, then an '@' later on the line",
			`SELECT dblink_connect('postgresql://db.example:5432/app'), 'ops` + "@" + `example.com'`, "",
			`SELECT dblink_connect('postgresql://db.example:<masked>` + "@" + `example.com'`},

		// a URL of any scheme: the same rule as form 1
		{"a URL of any scheme: https://", `SELECT http_get('` + pwdURL("https", "app", "Pw6https", "api.example/x") + `')`, "Pw6https",
			`SELECT http_get('` + pwdURL("https", "app", "<masked>", "api.example/x") + `')`},
		{"a URL of any scheme: mysql://", `SELECT mysql_fdw_url('` + pwdURL("mysql", "app", "Pw6my", "db/app") + `')`, "Pw6my",
			`SELECT mysql_fdw_url('` + pwdURL("mysql", "app", "<masked>", "db/app") + `')`},
		{"a URL of any scheme, a named over-mask: a plain text that only looks like a URL, then an '@' on its line",
			`SELECT 'see http://docs.example:8080/a', 'ops` + "@" + `example.com'`, "",
			`SELECT 'see http://docs.example:<masked>` + "@" + `example.com'`},

		// an E'...' literal after PASSWORD or IDENTIFIED BY with a backslash before its close: masked with the rest of
		// the text, as a dollar-quoted one (a backslash-escaped quote does not close it)
		{"an E'' literal with a backslash-escaped quote", `ALTER ROLE app PASSWORD E'Pw7\'Pw7tail' VALID UNTIL 'x'`, "Pw7tail",
			`ALTER ROLE app PASSWORD '<masked>'`},
		{"an E'' literal with a doubled quote, then a backslash-escaped one", `ALTER ROLE app PASSWORD E'Pw7''x\'Pw7tl2'`, "Pw7tl2",
			`ALTER ROLE app PASSWORD '<masked>'`},
		{"an E'' literal with no backslash keeps the text after it", `ALTER ROLE app PASSWORD E'Pw7plain' VALID UNTIL 'x'`, "Pw7plain",
			`ALTER ROLE app PASSWORD '<masked>' VALID UNTIL 'x'`},

		// form 2: PASSWORD or IDENTIFIED BY before a dollar-quoted literal - masked from its opening tag to the end of
		// the text (no reader of where the literal ends)
		{"form 2: a dollar-quoted literal", `CREATE ROLE app LOGIN PASSWORD $$Pw2dollar$$`, "Pw2dollar", `CREATE ROLE app LOGIN PASSWORD '<masked>'`},
		{"form 2: a tagged dollar-quoted literal, the text after it", `CREATE ROLE app LOGIN PASSWORD $p$Pw2tag$p$ VALID UNTIL 'infinity'`, "Pw2tag",
			`CREATE ROLE app LOGIN PASSWORD '<masked>'`},
		{"form 2: a dollar-quoted literal over two lines", "ALTER ROLE app PASSWORD $$Pw2\nline$$", "Pw2", `ALTER ROLE app PASSWORD '<masked>'`},

		// form 3: PASSWORD or IDENTIFIED BY before a U& literal (its doubled quotes inside it, UESCAPE after it)
		{"form 3: a U& literal", `CREATE ROLE app LOGIN PASSWORD U&'Pw3uamp'`, "Pw3uamp", `CREATE ROLE app LOGIN PASSWORD '<masked>'`},
		{"form 3: a U& literal with UESCAPE", `ALTER ROLE app PASSWORD U&'Pw3!0041''x' UESCAPE '!'`, "Pw3", `ALTER ROLE app PASSWORD '<masked>' UESCAPE '!'`},
		{"form 3: a lower-case u&", `alter role app password u&'Pw3low'`, "Pw3low", `alter role app password '<masked>'`},

		// form 4: PASSWORD before a word that is no literal, in a text that names a role, a user or a group (the
		// server refuses the command; pg_cron's command, a session's last statement and the log keep it): masked from
		// that word to the end of the text
		{"form 4: the refused command", `CREATE ROLE pwdforms_r LOGIN PASSWORD Pw4bareSecret`, "Pw4bareSecret",
			`CREATE ROLE pwdforms_r LOGIN PASSWORD '<masked>'`},
		{"form 4: words after it", `ALTER USER app WITH PASSWORD Pw4 two words VALID UNTIL 'x'`, "Pw4", `ALTER USER app WITH PASSWORD '<masked>'`},
		{"form 4: a comment inside the head", `ALTER /* c */ ROLE app PASSWORD Pw4cmt`, "Pw4cmt", `ALTER /* c */ ROLE app PASSWORD '<masked>'`},
		{"form 4: a bare one before a quoted one", `ALTER ROLE a PASSWORD Pw4first; ALTER ROLE b PASSWORD 'Pw4second'`, "Pw4",
			`ALTER ROLE a PASSWORD '<masked>'`},
		{"form 4: a group", `ALTER GROUP g PASSWORD Pw4grp`, "Pw4grp", `ALTER GROUP g PASSWORD '<masked>'`},
		{"form 4, a guard: PASSWORD NULL is kept", `ALTER ROLE app PASSWORD NULL`, "", `ALTER ROLE app PASSWORD NULL`},
		{"form 4, a guard: PASSWORD NULL before a semicolon", `ALTER ROLE app PASSWORD NULL; SELECT 1`, "", `ALTER ROLE app PASSWORD NULL; SELECT 1`},
		{"form 4, a guard: a parameter", `ALTER ROLE app PASSWORD $1`, "", `ALTER ROLE app PASSWORD '<masked>'`},
		{"form 4, a guard: a password column with no role, user or group named", `SELECT id, password FROM accounts WHERE id = 1`, "",
			`SELECT id, password FROM accounts WHERE id = 1`},

		// the separator: what the server's lexer reads between the word and its value - nothing before a plain quote
		// (scan.l: a keyword ends where no identifier character follows), white space, a block comment (they nest), a
		// line comment. A comment opener after the word masks the rest of the text (no pattern counts nested comments).
		{"the separator: no white space before a plain quote", `ALTER ROLE app PASSWORD'Pw8zero'`, "Pw8zero", `ALTER ROLE app PASSWORD'<masked>'`},
		{"the separator: a block comment before a quoted value", `ALTER ROLE app PASSWORD/**/'Pw8cmt' VALID UNTIL 'x'`, "Pw8cmt",
			`ALTER ROLE app PASSWORD'<masked>'`},
		{"the separator: a block comment before a dollar quote", `ALTER ROLE app PASSWORD/**/$$Pw8dol$$`, "Pw8dol", `ALTER ROLE app PASSWORD'<masked>'`},
		{"the separator: a comment before a U& literal", `ALTER ROLE app PASSWORD /* c */ U&'Pw8uamp'`, "Pw8uamp", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the separator: a comment before an E'' literal", `ALTER ROLE app PASSWORD/**/E'Pw8\'esc'`, "Pw8", `ALTER ROLE app PASSWORD'<masked>'`},
		{"the separator: a nested block comment", `ALTER ROLE app PASSWORD /* a /* b */ c */ 'Pw8nest' VALID UNTIL 'x'`, "Pw8nest",
			`ALTER ROLE app PASSWORD '<masked>'`},
		{"the separator: a line comment, the value on the next line", "ALTER ROLE app PASSWORD -- c\n'Pw8line'", "Pw8line", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the separator: a comment between IDENTIFIED and BY", `CREATE USER u IDENTIFIED/**/BY 'Pw8ib'`, "Pw8ib", `CREATE USER u IDENTIFIED'<masked>'`},
		{"the separator: a comment after IDENTIFIED BY", `CREATE USER u IDENTIFIED BY/**/'Pw8ib2'`, "Pw8ib2", `CREATE USER u IDENTIFIED BY'<masked>'`},

		// the quoted option name: a user mapping's or a server's "password" option, its name in double quotes, in any case
		{"the quoted option name", `CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', "password" 'Pw8opt')`, "Pw8opt",
			`CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', "password" '<masked>')`},
		{"the quoted option name in another case", `ALTER USER MAPPING FOR u SERVER s OPTIONS (SET "Password" 'Pw8opc')`, "Pw8opc",
			`ALTER USER MAPPING FOR u SERVER s OPTIONS (SET "Password" '<masked>')`},
		{"the quoted option name as a U& identifier", `CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', U&"password" 'Pw22u')`, "Pw22u",
			`CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', U&"password" '<masked>')`},
		{"the quoted option name as a U& identifier with UESCAPE", `CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', U&"password" UESCAPE '!' 'Pw25ue')`,
			"Pw25ue", `CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', U&"password" '<masked>')`},
		// UESCAPE takes any string constant (parser.c REL_18 L256-275 'had better be SCONST'; scan.l returns SCONST for a
		// plain and an E'...' literal and for a dollar-quoted string: REL_18 L612-623 and L756-763, REL_13 L587-598 and
		// L731-738), and a comment may stand before it, which the patterns cannot follow - the rest of the text is masked
		{"the quoted option name as a U& identifier, UESCAPE with an E'' literal", `ALTER SERVER s OPTIONS (ADD U&"password" UESCAPE E'!' 'Pw32ue')`,
			"Pw32ue", `ALTER SERVER s OPTIONS (ADD U&"password" '<masked>')`},
		{"the quoted option name as a U& identifier, UESCAPE with a dollar-quoted literal", `ALTER SERVER s OPTIONS (ADD U&"password" UESCAPE $$!$$ 'Pw32ud')`,
			"Pw32ud", `ALTER SERVER s OPTIONS (ADD U&"password" '<masked>')`},
		{"the quoted option name as a U& identifier, a comment after UESCAPE", `ALTER SERVER s OPTIONS (ADD U&"password" UESCAPE /* c */ '!' 'Pw32uc')`,
			"Pw32uc", `ALTER SERVER s OPTIONS (ADD U&"password" '<masked>'`},
		// UESCAPE's escape is any string constant of one byte (parser.c REL_18 L256-275, REL_13 L211-230), in every
		// spelling scan.l gives an SCONST: the read takes a plain or E'...'
		// literal of one character other than a quote or a backslash, not continued on a later line, and a dollar quote
		// whose tag is any run pwDollarRE reads - a tagged quote is a point of doubt that runs to the text's end, so the
		// text after the value goes with it; any other spelling after UESCAPE masks the text from there to its end. No
		// role head (ALTER SERVER): no other rule reaches the value.
		{"UESCAPE, a dollar quote whose tag holds a digit", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE $q1$!$q1$ 'Pw42dg')`,
			"Pw42dg", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, a dollar quote whose tag holds a byte from 0x80 up", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE $é$!$é$ 'Pw42hb')`,
			"Pw42hb", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		// The E'' octal, hex and Unicode escapes and the doubled backslash each hold a backslash, so the read cuts them and
		// the text after the value goes with it (the named cost); an E'' literal of one plain character holds none and is
		// read exactly (the ADD row above and the guard below).
		{"UESCAPE, an E'' octal escape", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE E'\041' 'Pw42eo')`,
			"Pw42eo", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, an E'' hex escape", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE E'\x21' 'Pw42ex')`,
			"Pw42ex", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, an E'' Unicode escape", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE E'\u0021' 'Pw42eu')`,
			"Pw42eu", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, an E'' doubled backslash", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE E'\\' 'Pw42ed')`,
			"Pw42ed", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, a doubled backslash (one character with standard_conforming_strings off)", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE '\\' 'Pw42sb')`,
			"Pw42sb", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, the escape literal continued on the next line ('!' and '' are the one literal '!')",
			"ALTER SERVER s OPTIONS (SET U&\"password\" UESCAPE '!'\n'' 'Pw42lc')", "Pw42lc", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"UESCAPE, an E'' literal of one plain character, read (a guard)", `ALTER SERVER s OPTIONS (SET U&"password" UESCAPE e'!' 'Pw42eg')`,
			"Pw42eg", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>')`},
		{"the cost, named: a backslash as UESCAPE's character (its meaning turns on standard_conforming_strings) loses the statement's rest",
			`ALTER SERVER s OPTIONS (SET U&"password" UESCAPE '\' 'Pw42bc')`, "Pw42bc", `ALTER SERVER s OPTIONS (SET U&"password" '<masked>'`},
		{"a plain literal whose escaped quote is not its first backslash (standard_conforming_strings off)",
			`ALTER ROLE app PASSWORD 'a\\b\'Pw23tail'`, "Pw23tail", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the cost, named: a plain literal holding a backslash with the setting on loses the statement's rest",
			`ALTER ROLE app PASSWORD 'Pw26\x' VALID UNTIL 'infinity'`, "Pw26", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the quoted option name before a bare word (refused by the server, kept by the log)",
			`CREATE USER MAPPING FOR u SERVER s OPTIONS ("password" Pw8bareopt)`, "Pw8bareopt", `CREATE USER MAPPING FOR u SERVER s OPTIONS ("password" '<masked>'`},

		// the pair as libpq reads it (fe-connect.c's conninfo_parse): blanks around '=', a quoted value with a
		// backslash escaping, a bare value to white space with a backslash escaping; a value whose end the pattern
		// cannot read - opened by a statement literal's doubled quote, or never closed - masked to the text's end
		{"the pair: spaces around '='", `CREATE SUBSCRIPTION s CONNECTION 'host=h password = Pw8sp dbname=d' PUBLICATION p`, "Pw8sp",
			`CREATE SUBSCRIPTION s CONNECTION 'host=h password=<masked> dbname=d' PUBLICATION p`},
		{"the pair: a quoted value in a statement's literal (its quotes doubled), masked to the text's end",
			`SELECT dblink_connect('host=h password=''Pw8 qs'' dbname=d')`, "Pw8", `SELECT dblink_connect('host=h password=<masked>`},
		// a quote right after '=' may close a statement's literal as well as open a quoted value, and no copy can tell
		// which: the value is masked to the text's end unless what follows that quote is one a closed value keeps
		// (pwNotKeepSQL) - the named cost: a quoted pair value outside a literal loses the text after it
		{"the pair: a quoted value with a space, masked to the text's end", `host=h password='Pw8 q w' dbname=d`, "Pw8", `host=h password=<masked>`},
		{"the pair: a quoted value with a backslash-escaped quote, masked to the text's end", `host=h password='Pw8\'bq' dbname=d`, "Pw8",
			`host=h password=<masked>`},
		{"the pair: a quoted value never closed, masked to the text's end", "host=h password='Pw8open dbname=d\nport=5432 Pw8openb", "Pw8open",
			"host=h password=<masked>"},
		// the pair's quoted value as a statement's E'' literal writes it (its quotes backslash-escaped) and one that holds a
		// line break: libpq reads each whole (fe-connect.c's conninfo_parse: a quoted value ends at an unescaped quote)
		{"the pair: a doubled-quote value that holds a line break, masked to the text's end",
			"SELECT dblink_connect('host=h password=''w\nPw9dbl'' dbname=d')", "Pw9dbl", `SELECT dblink_connect('host=h password=<masked>`},
		{"the pair: a backslash-escaped value that holds a line break, masked to the text's end",
			"SELECT dblink_connect(E'host=h password=\\'w\nPw9bsl\\' dbname=d')", "Pw9bsl", `SELECT dblink_connect(E'host=h password=<masked>`},

		// the open tail: a text that ends inside a literal after the word or inside a URL's authority with no '@' - a
		// statement the server or the read cut (track_activity_query_size, the statements read's 16,384 characters) -
		// is masked to its end
		{"the open tail: a literal the text ends inside", "ALTER ROLE app PASSWORD 'Pw9cut", "Pw9cut", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the open tail: an E'' literal the text ends inside", "ALTER ROLE app PASSWORD E'Pw9cute", "Pw9cute", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the open tail: a U& literal the text ends inside", "ALTER ROLE app PASSWORD U&'Pw9cutu", "Pw9cutu", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the open tail: a continued literal's second piece the text ends inside", "ALTER ROLE app PASSWORD 'w'\n'Pw9cutc", "Pw9cutc",
			`ALTER ROLE app PASSWORD '<masked>'`},
		{"the open tail: a URL's password the text ends inside", "SELECT dblink_connect('postgresql://app:Pw9cutp", "Pw9cutp",
			`SELECT dblink_connect('postgresql://app:<masked>`},
		{"the open tail, the named cost: a URL's user part the text ends inside", "SELECT dblink_connect('postgresql://appuser", "",
			`SELECT dblink_connect('postgresql://<masked>`},
		{"the open tail, a guard: a URL with a host and a port inside a closed literal", "SELECT dblink_exec('postgresql://db:5432/app', 'VACUUM')", "",
			"SELECT dblink_exec('postgresql://db:5432/app', 'VACUUM')"},
		{"the pair: a quoted value with backslash-escaped quotes, masked to the text's end",
			`SELECT dblink_connect(E'host=h password=\'Pw9 esc\' dbname=d')`, "Pw9", `SELECT dblink_connect(E'host=h password=<masked>`},
		{"the pair: a quoted value that holds a line break, masked to the text's end", "host=h password='Pw9brk\nPw9brkb' dbname=d", "Pw9brk",
			"host=h password=<masked>"},

		// a literal continued across a line: the server joins 'a' <newline> 'b' into one ('ab'; scan.l's quotecontinue,
		// a line comment between the pieces too), so every piece is the password
		{"the continued literal: two pieces", "ALTER ROLE app PASSWORD 'Pw9first'\n'Pw9second'", "Pw9second", `ALTER ROLE app PASSWORD '<masked>'`},
		{"the continued literal: a line comment between the pieces", "ALTER ROLE app PASSWORD 'Pw9cfirst'\n-- c\n  'Pw9csecond' VALID UNTIL 'x'",
			"Pw9csecond", `ALTER ROLE app PASSWORD '<masked>' VALID UNTIL 'x'`},
		// a line comment on the first piece's own line, before the line break, joins the pieces too (scan.l's
		// whitespace_with_newline takes a comment before its newline; as PostgreSQL 13 and 18 read it)
		{"the continued literal: a line comment on the first piece's line", "ALTER ROLE app PASSWORD 'Pw10a' -- note\n'Pw10b'", "Pw10b",
			`ALTER ROLE app PASSWORD '<masked>'`},
		{"the open tail: a piece after a line comment on the first piece's line, the text ends inside it", "ALTER ROLE app PASSWORD 'w' -- c\n'Pw10cut",
			"Pw10cut", `ALTER ROLE app PASSWORD '<masked>'`},
		// an E'' literal's later piece is read with E's escapes (PostgreSQL 13 and 18 read E'first' -- c <newline>
		// 'sec\'ond' as firstsec'ond), so a backslash-escaped quote does not end it
		{"the continued literal: an E'' literal's later piece with a backslash-escaped quote", "ALTER ROLE app PASSWORD E'Pw14a'\n'Pw14\\'b'", "Pw14",
			`ALTER ROLE app PASSWORD '<masked>'`},
		// a text that ends right after a backslash, inside the pair's quoted value and inside an E'' literal's later
		// piece
		// (an unclosed $$ before it is a point of doubt; [c] passes over the word password before '=', whose value the pair
		// rule takes - masking from the word would leave the pair rule's open mark for a second pass to read again)
		{"the pair: a quoted value the text ends inside right after a backslash", `SELECT dblink_connect($$host=h password='Pw11bs\`, "Pw11bs",
			`SELECT dblink_connect($$host=h password=<masked>`},
		{"the open tail: an E'' literal's later piece the text ends inside right after a backslash", "ALTER ROLE app PASSWORD E'w'\n'Pw11e\\",
			"Pw11e", `ALTER ROLE app PASSWORD '<masked>'`},
		// a bare pair value takes a backslash before any byte, a line break too (fe-connect.c's conninfo_parse
		// copies the byte after a backslash)
		{"the pair: a bare value with a backslash-escaped line break", "host=h password=Pw12a\\\nPw12b dbname=d", "Pw12b",
			"host=h password=<masked> dbname=d"},
		{"the pair: a bare value that opens with a backslash-escaped line break", "host=h password=\\\nPw12c dbname=d", "Pw12c",
			"host=h password=<masked> dbname=d"},
		// a cut URL password that holds a doubled quote (a statement literal's) or an '@' - the part after the
		// masked '@' with no '/', blank or quote to the text's end is masked too; the cost, named: a URL that ends at its host
		// with nothing after it loses the host; the guard: a complete URL in a closed literal keeps its host
		{"the open tail: a URL's password with a doubled quote the text ends inside", "SELECT dblink_connect('postgresql://app:Pw13''q9", "q9",
			"SELECT dblink_connect('postgresql://app:<masked>"},
		{"the open tail: a URL's password with an '@' the text ends inside", "SELECT dblink_connect('postgresql://app:Pw13@9cut", "9cut",
			"SELECT dblink_connect('postgresql://app:<masked>@<masked>"},
		{"the open tail, a guard: a URL with a password and a host inside a closed literal", "SELECT dblink_connect('postgresql://app:Pw13g@db')", "Pw13g",
			"SELECT dblink_connect('postgresql://app:<masked>@db')"},
		// a word at the end of an earlier literal is no word before a value: the password of a later statement is masked
		{"the word at an earlier literal's end, a later statement's password", "SELECT 'password' AS k; ALTER ROLE app PASSWORD 'Pw16w'", "Pw16w",
			"SELECT 'password' AS k; ALTER ROLE app PASSWORD '<masked>'"},
		// a pair value joined to what follows by || - a quote that closes it, the statement literal's own closer right
		// after '=' or the end of a bare value, then || - is masked to the text's end, since the value goes on past the
		// quote; a pair in a quoted value then ||, and a || on the next line, too (the cost, named: a later part that holds
		// no password is masked with it)
		{"the pair: a value joined from two literals with ||", `SELECT dblink_connect('host=h user=u password=' || 'Pw24x')`, "Pw24x",
			`SELECT dblink_connect('host=h user=u password=<masked>`},
		{"the pair: a bare value's tail joined with ||", `SELECT dblink_connect('host=h user=u password=Pw24' || 'y24j')`, "y24j",
			`SELECT dblink_connect('host=h user=u password=<masked>`},
		{"the pair: a value joined with || on the next line", "SELECT dblink_connect('host=h password='\n  || 'Pw24n')", "Pw24n",
			`SELECT dblink_connect('host=h password=<masked>`},
		{"the pair, a guard: a value joined with || to a column (no quote after it: to the end already)",
			`SELECT dblink_connect('host=h password=' || pw24col) FROM t`, "pw24col",
			`SELECT dblink_connect('host=h password=<masked>`},
		{"the pair: a quoted value joined with ||", `host=h password='Pw24q' || 'z24q'`, "z24q", `host=h password=<masked>`},
		{"the pair, a guard: a joined value inside a statement's literal (its quotes doubled, to the end already)",
			`SELECT dblink_exec('c', 'SELECT dblink_connect(''host=h password='' || ''Pw24d'')')`, "Pw24d",
			`SELECT dblink_exec('c', 'SELECT dblink_connect(''host=h password=<masked>`},
		{"the pair, a named over-mask: a later part with no password", `SELECT 'host=h password=Pw24k' || ' sslmode=require' AS c`, "Pw24k",
			`SELECT 'host=h password=<masked>`},
		// a value joined in any other way - concat's, concat_ws's or any function's next argument, T-SQL's +, format's
		// %s - goes on past the quote too, so it is masked to the text's end: a quoted value whose close is followed by an
		// odd number of quotes, a quoted value of signs alone, a value opened by '%'; a value whole inside its own literal
		// keeps what follows the literal, and a T-SQL quoted value with an even number of quotes after it keeps the rest
		{"the pair: an empty value at the literal's close, concat's next argument", `SELECT dblink_connect(concat('host=h password=', 'Jn26c'))`,
			"Jn26c", `SELECT dblink_connect(concat('host=h password=<masked>`},
		{"the pair: an empty value at the literal's close, concat_ws's next argument", `SELECT concat_ws(' ', 'host=h password=', 'Jn26w')`,
			"Jn26w", `SELECT concat_ws(' ', 'host=h password=<masked>`},
		{"the pair: an empty value at the literal's close, T-SQL's +", `SET @cs = 'Server=h;User ID=sa;Password=' + 'Jn26p' + ';'`,
			"Jn26p", `SET @cs = 'Server=h;User ID=sa;Password=<masked>`},
		{"the pair: format's %s, its value the next argument", `SELECT dblink_connect(format('host=h password=%s', 'Jn26f'))`,
			"Jn26f", `SELECT dblink_connect(format('host=h password=<masked>`},
		{"the pair: format's %s with a pair after it in the literal", `SELECT dblink_connect(format('host=h password=%s sslmode=require', 'Jn26s'))`,
			"Jn26s", `SELECT dblink_connect(format('host=h password=<masked>`},
		{"the pair: an empty value at the literal's close, a function's next argument", `SELECT app.open_link('host=h dbname=d password=', 'Jn26a', 5)`,
			"Jn26a", `SELECT app.open_link('host=h dbname=d password=<masked>`},
		{"the pair: an empty value at the literal's close, the next argument inside a call", `SELECT dblink_connect(concat('host=h password=', lower('Jn26L')))`,
			"Jn26L", `SELECT dblink_connect(concat('host=h password=<masked>`},
		{"the pair: an empty value at the literal's close, a blank literal between", `SELECT concat('host=h password=', ' ', 'Jn26b')`,
			"Jn26b", `SELECT concat('host=h password=<masked>`},
		{"the pair, a guard: a value whole inside its own literal keeps what follows the literal", `SELECT 'host=h password=Jn26k' AS c, y FROM t`,
			"Jn26k", `SELECT 'host=h password=<masked> AS c, y FROM t`},
		{"the pair, the named cost: a T-SQL quoted value loses the options after it", `ALTER LOGIN app WITH PASSWORD = 'Jn26g', DEFAULT_LANGUAGE = 'us_english'`,
			"Jn26g", `ALTER LOGIN app WITH PASSWORD=<masked>`},
		{"the pair: a closed quoted value with a character glued after its quote", `host=h password='Jn27q';sslmode=require`,
			"Jn27q", `host=h password=<masked>`},
		// a value that runs into a quote - empty, right after '=', or a bare run - may have ended at its literal's close: it
		// is masked to the text's end unless the next token after that quote is one a closed value keeps (AS, FROM, WHERE,
		// ')', ';' or the text's end; pwNotKeepSQL); a text cut before its quotes are even reaches the end by the same
		// reading; and a quoted value's odd-quote reading may pass a comment by (a lone quote in a comment is no quote)
		{"the pair: a value whole inside its literal, the next argument a literal", `SELECT dblink_connect(concat('host=h password=ab', 'Jn28cd'))`,
			"Jn28cd", `SELECT dblink_connect(concat('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, concat's next argument", `concat('host=h password=abc', 'def')`, "def",
			`concat('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, T-SQL's +", `'Server=h;Password=abc' + 'def'`, "def", `'Server=h;Password=<masked>`},
		// its marker is 'my secret', not the bare word: a stored text another row keeps by design holds 'secret' in a
		// name (oauth_client_secret<masked>), and the stored cron rewrite's check counts every row that holds the marker
		{"the pair: an empty value at the literal's close, a later comment holding a quote", `SELECT myfn('host=h password=', 1, 'my secret') -- don't`,
			"my secret", `SELECT myfn('host=h password=<masked>`},
		{"the pair: an empty value at the literal's close, the text cut inside the next literal", "SELECT dblink_connect(concat('host=h password=', lower('my Jn28sc",
			"Jn28sc", `SELECT dblink_connect(concat('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, the text cut inside the next literal", "SELECT concat('host=h password=ab', lower('Jn28 cutv",
			"cutv", `SELECT concat('host=h password=<masked>`},
		{"the pair: a quoted value's odd quotes counted past a line comment", `SELECT 'host=h password=' AS c, 'my Jn28y' -- it's`,
			"Jn28y", `SELECT 'host=h password=<masked>`},
		{"the pair: a quoted value's odd quotes counted past a block comment", `SELECT 'host=h password=' AS c, 'my Jn28b' /* it's */`,
			"Jn28b", `SELECT 'host=h password=<masked>`},
		{"the pair, a guard: a value whole inside its literal, then FROM", `SELECT 'host=h password=Jn28f' FROM t`, "Jn28f",
			`SELECT 'host=h password=<masked> FROM t`},
		{"the pair, a guard: a value whole inside its literal, then WHERE", `SELECT 'host=h password=Jn28w' WHERE true`, "Jn28w",
			`SELECT 'host=h password=<masked> WHERE true`},
		{"the pair, a guard: a value whole inside its literal, then lower-case as", `select 'host=h password=Jn28l' as c from t`, "Jn28l",
			`select 'host=h password=<masked> as c from t`},
		{"the pair, a guard: a value whole inside its literal, then ')'", `SELECT myfn('host=h password=Jn28r') FROM t`, "Jn28r",
			`SELECT myfn('host=h password=<masked> FROM t`},
		{"the pair, a guard: a value whole inside its literal, then ';'", `SELECT 'host=h password=Jn28e'; SELECT 2`, "Jn28e",
			`SELECT 'host=h password=<masked> SELECT 2`},
		{"the pair, a guard: a value whole inside its literal at the text's end", `SELECT 'host=h password=Jn28z'`, "Jn28z",
			`SELECT 'host=h password=<masked>`},
		{"the pair, the named cost: a keyword not on the keep list (ASC) loses the rest", `SELECT x FROM t ORDER BY 'host=h password=Jn28o' ASC, y`,
			"Jn28o", `SELECT x FROM t ORDER BY 'host=h password=<masked>`},
		{"the pair: a value whole inside its literal, then an identifier that only folds to AS (the long s)", "SELECT 'host=h password=Jn28q' Aſ, y FROM t",
			"Jn28q", `SELECT 'host=h password=<masked>`},
		// a keep token can stand between the literal's close and a join: ')'
		// keeps only when what follows it past blanks alone is ';', the text's end, FROM, WHERE or AS and a name, a comment
		// after it cuts, and AS never keeps where a ')' closes after it (inside an open parenthesis: a CAST); the password
		// the server builds runs on past the literal, so each is masked to the text's end
		{"the pair: a value whole inside its literal, ')' then '||' (lower(...) joined)", `SELECT dblink_connect(lower('host=h password=ab') || 'Mn43lo')`,
			"Mn43lo", `SELECT dblink_connect(lower('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, AS inside CAST(...) joined by '||'", `SELECT dblink_connect(CAST('host=h password=ab' AS text) || 'Mn43ca')`,
			"Mn43ca", `SELECT dblink_connect(CAST('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, ')' of T-SQL's CONVERT(...) joined by '+'", `SELECT CONVERT(varchar(99), 'Server=h;Password=ab') + 'Mn43cv'`,
			"Mn43cv", `SELECT CONVERT(varchar(99), 'Server=h;Password=<masked>`},
		{"the pair: a value whole inside its literal, a nested '))' then '||'", `SELECT dblink_connect(lower(upper('host=h password=ab')) || 'Mn43nn')`,
			"Mn43nn", `SELECT dblink_connect(lower(upper('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, ')' then ',' and a next argument", `SELECT concat(lower('host=h password=ab'), 'Mn43cm')`,
			"Mn43cm", `SELECT concat(lower('host=h password=<masked>`},
		{"the pair: a value whole inside its literal, ')' then a comment and '||'", `SELECT dblink_connect(lower('host=h password=ab') /* c */ || 'Mn43cc')`,
			"Mn43cc", `SELECT dblink_connect(lower('host=h password=<masked>`},
		{"the pair, a guard: a value whole inside its literal, ')' then AS and a name", `SELECT lower('host=h password=Mn43ga') AS c FROM t`,
			"Mn43ga", `SELECT lower('host=h password=<masked> AS c FROM t`},
		{"the pair, a guard: a value whole inside its literal, ')' then ';'", `SELECT lower('host=h password=Mn43gs'); SELECT 2`,
			"Mn43gs", `SELECT lower('host=h password=<masked> SELECT 2`},
		{"the pair, the named cost: an alias inside a parenthesis (a subquery's) loses the rest", `SELECT (SELECT 'host=h password=Mn43sq' AS c FROM t) AS d`,
			"Mn43sq", `SELECT (SELECT 'host=h password=<masked>`},
		// not covered, as README says, each pinned as the mask leaves it: an option name written with a Unicode escape,
		// ODBC's braces (the value to its first blank) and ADO.NET's value with a blank; PostgreSQL 18's
		// oauth_client_secret pair is cut by the T-SQL forms' SECRET = rule (a name that ends in secret before '='), to the
		// text's end
		{"not covered: the option name in a Unicode escape", `CREATE USER MAPPING FOR u SERVER s OPTIONS (U&"p\0061ssword" 'Pw15u')`, "",
			`CREATE USER MAPPING FOR u SERVER s OPTIONS (U&"p\0061ssword" 'Pw15u')`},
		{"an oauth_client_secret pair, cut by SECRET = to the text's end", `host=h oauth_client_id=c oauth_client_secret=Pw15o dbname=d`, "Pw15o",
			`host=h oauth_client_id=c oauth_client_secret<masked>`},
		{"not covered: ODBC's braces, the value to its first blank", `Driver={PostgreSQL};Server=h;Pwd={Pw15 odbc};Database=d`, "",
			`Driver={PostgreSQL};Server=h;Pwd=<masked> odbc};Database=d`},
		{"not covered: ADO.NET's value with a blank, the value to its first blank", `Host=h;Password=Pw15 ado;Database=d`, "",
			`Host=h;Password=<masked> ado;Database=d`},

		// the token read: [b] a word inside a literal, a dollar-quoted body or a comment
		// that holds a statement of its own masks that token's rest after the word, the token's closer kept (r2-r5)
		{"pg_cron's command in a literal, its quotes doubled", `SELECT cron.schedule('rot', '0 0 * * *', 'ALTER ROLE app PASSWORD ''Pw18a''')`,
			"Pw18a", `SELECT cron.schedule('rot', '0 0 * * *', 'ALTER ROLE app PASSWORD<masked>')`},
		{"pg_cron's command as a dollar-quoted body", `SELECT cron.schedule('rot', '0 0 * * *', $$ALTER ROLE app PASSWORD 'Pw18b'$$)`,
			"Pw18b", `SELECT cron.schedule('rot', '0 0 * * *', $$ALTER ROLE app PASSWORD<masked>$$)`},
		{"a DO block's body", `DO $$ BEGIN CREATE ROLE a LOGIN PASSWORD 'Pw18c'; END $$`, "Pw18c", `DO $$ BEGIN CREATE ROLE a LOGIN PASSWORD<masked>$$`},
		// [c] a tagged dollar quote is a point of doubt (no back reference): the rest of the text from the first word
		{"a DO block's tagged body, from the first word to the text's end", `DO $fn$ BEGIN CREATE ROLE a LOGIN PASSWORD 'Pw18d'; END $fn$`, "Pw18d",
			`DO $fn$ BEGIN CREATE ROLE a LOGIN PASSWORD<masked>`},
		{"a line comment that holds a statement", "SELECT 1; -- ALTER ROLE a PASSWORD 'Pw18e'", "Pw18e", "SELECT 1; -- ALTER ROLE a PASSWORD<masked>"},
		{"a block comment that holds a statement", `SELECT 1 /* ALTER ROLE a PASSWORD 'Pw18f' */ FROM t`, "Pw18f", `SELECT 1 /* ALTER ROLE a PASSWORD<masked>*/ FROM t`},
		// r6, the table's t1: a word that is a literal's last content is kept byte for byte
		{"r6, t1: the word as a literal's last content is kept", `SELECT id FROM audit WHERE kind = 'password' ORDER BY id`, "",
			`SELECT id FROM audit WHERE kind = 'password' ORDER BY id`},
		{"r6, t1: a pattern that ends in the word is kept", `SELECT * FROM t WHERE k LIKE '%password'`, "", `SELECT * FROM t WHERE k LIKE '%password'`},
		{"r6, t1: a VALUES list's literal that is the word is kept", `INSERT INTO kinds VALUES ('password')`, "", `INSERT INTO kinds VALUES ('password')`},
		// r7: the option name in double quotes and IDENTIFIED BY at an earlier literal's end
		{"the quoted option name at an earlier literal's end", `SELECT 'opt "password"' AS k; ALTER ROLE app PASSWORD 'Pw18g'`, "Pw18g",
			`SELECT 'opt "password"' AS k; ALTER ROLE app PASSWORD '<masked>'`},
		{"IDENTIFIED BY at an earlier literal's end", `SELECT 'identified by' AS k; CREATE USER u IDENTIFIED BY 'Pw18h'`, "Pw18h",
			`SELECT 'identified by' AS k; CREATE USER u IDENTIFIED BY '<masked>'`},
		// still a limit, pinned as stored: a password passed apart from the word
		{"still a limit: a password passed apart from the word", `SELECT format('ALTER ROLE %I PASSWORD %L', r, 'Pw18i') FROM roles r`, "",
			`SELECT format('ALTER ROLE %I PASSWORD<masked>', r, 'Pw18i') FROM roles r`},
		// the table: t3 an uncut statement whose literal never closes; t4 and t5 a stray quote before a literal the text
		// ends inside (cut or never closed: the mask cannot tell them apart); t6 a complete statement with such a quote and
		// a literal that ends in the word, kept
		{"an uncut statement whose literal never closes", "ALTER ROLE app PASSWORD 'Pw19open; SELECT 1", "Pw19open", `ALTER ROLE app PASSWORD '<masked>'`},
		{"t4, t5: a stray quote in a line comment before a literal the text ends inside", "-- it's\nALTER ROLE app PASSWORD 'Pw19c", "Pw19c",
			"-- it's\nALTER ROLE app PASSWORD '<masked>'"},
		{"t4, t5: a backslash-escaped quote in an E'' literal before a literal the text ends inside", `SELECT E'it\'s'; ALTER ROLE app PASSWORD 'Pw19e`, "Pw19e",
			`SELECT E'it\'s'; ALTER ROLE app PASSWORD '<masked>'`},
		{"t4, t5: a quoted identifier holding a quote before a literal the text ends inside", `SELECT "it's"; ALTER ROLE app PASSWORD 'Pw19q`, "Pw19q",
			`SELECT "it's"; ALTER ROLE app PASSWORD '<masked>'`},
		{"a stray quote in a line comment, then a literal that ends in the word, kept", "-- it's\nSELECT 'password' AS k FROM t", "",
			"-- it's\nSELECT 'password' AS k FROM t"},
		{"a quoted identifier holding a quote, then a literal that ends in the word, kept", `SELECT "it's", 'password' AS k FROM t`, "",
			`SELECT "it's", 'password' AS k FROM t`},
		// a URL ends at white space, so the tail applies only where the text ends inside it; the costs by shape
		{"the URL tail's guard: a URL in a comment with a line after it is kept", "SELECT 1 -- see http://wiki:8080/page\nFROM t", "",
			"SELECT 1 -- see http://wiki:8080/page\nFROM t"},
		{"the URL tail's named cost: a text that ends right after a host and a port", "SELECT 1 -- see http://wiki:8080", "", "SELECT 1 -- see http://wiki:<masked>"},
		{"the URL tail's named cost: the pair's empty quoted value masks the rest", "host=h password='' dbname=d", "", "host=h password=<masked>"},
		// [c] the named cost, each point of doubt by its shape: the rest of the text from the first word past it
		{"[c] the named cost: a nested block comment, then a literal that ends in the word", "/* a /* b */ c */ SELECT 'password' AS k", "",
			"/* a /* b */ c */ SELECT 'password<masked>"},
		{"[c] the named cost: a tagged dollar quote, then a literal that ends in the word",
			"CREATE FUNCTION f() RETURNS text AS $fn$ SELECT 'password' $fn$ LANGUAGE sql", "", "CREATE FUNCTION f() RETURNS text AS $fn$ SELECT 'password<masked>"},
		{"[c] the named cost: a plain literal with a backslash before its quote, then a literal that ends in the word", `SELECT 'C:\' AS p, 'password' AS k`, "",
			`SELECT 'C:\' AS p, 'password<masked>`},
		{"[c] an E'' literal right after an identifier character", `SELECT typE'x\' PASSWORD 'Pw19f'`, "Pw19f", `SELECT typE'x\' PASSWORD<masked>`},
		// [b] the named cost: a word inside a token followed by more of it - a remark, a name
		{"[b] the named cost: a remark that names the word", `COMMENT ON ROLE app IS 'password rotated monthly'`, "", `COMMENT ON ROLE app IS 'password<masked>'`},
		{"[b] the named cost: a name inside a literal that holds the word", `SELECT 'password_hash' AS c`, "", `SELECT 'password<masked>' AS c`},
		// a [b] token, then a second statement with its own password - the token's rest masked, its
		// closer written, the second value masked by [a], the text between them as it stands
		{"[b] then [a]: a remark that names the word, then a statement with its own password", `SELECT 'the password is here' AS k; ALTER ROLE a PASSWORD 'Pw21x'`,
			"Pw21x", `SELECT 'the password<masked>' AS k; ALTER ROLE a PASSWORD '<masked>'`},
		// [b] skips a word whose next non-blank character in the token is '=' only where the pair
		// rule takes the value - the word password itself; each '=' form inside a token, no byte of the value readable
		{"[b] '=' inside a token: an empty value before a later word (libpq reads the later word)", `SELECT dblink_connect('password= dbname=Pw21a host=h')`,
			"Pw21a", `SELECT dblink_connect('password=<masked> host=h')`},
		{"[b] '=' inside a token: a value opened by a doubled quote that never closes", `SELECT dblink_connect('host=h password=''Pw21b dbname=d')`,
			"Pw21b", `SELECT dblink_connect('host=h password=<masked>`},
		{"[b] '=' inside a token: a value opened by a quote in a comment that never closes", "SELECT 1 -- host=h password='Pw21c\nFROM t", "Pw21c",
			"SELECT 1 -- host=h password=<masked>"},
		{"[b] '=' inside a token: a value in a dollar quote inside a literal", `SELECT dblink_connect('host=h password=$$Pw21d$$ dbname=d')`, "Pw21d",
			`SELECT dblink_connect('host=h password=<masked> dbname=d')`},
		{"[b] '=' inside a token: a line break between '=' and the value", "SELECT dblink_connect('host=h password=\nPw21e dbname=d')", "Pw21e",
			"SELECT dblink_connect('host=h password=<masked> dbname=d')"},
		{"[b] '=' inside a token: two '='", `SELECT dblink_connect('host=h password==Pw21f dbname=d')`, "Pw21f",
			`SELECT dblink_connect('host=h password=<masked> dbname=d')`},
		{"[b] '=' inside a token: an empty value at the token's end", `SELECT dblink_connect('host=h password=')`, "",
			`SELECT dblink_connect('host=h password=<masked>`},
		{"[b] '=' inside a token after the quoted option name, no pair: the token's rest", `SELECT 'OPTIONS ("password" = ''Pw21g'')' AS o`, "Pw21g",
			`SELECT 'OPTIONS ("password"<masked>' AS o`},
		{"[b] '=' inside a token after IDENTIFIED, no pair: the token's rest", `SELECT 'identified=Pw21h' AS o`, "Pw21h", `SELECT 'identified<masked>' AS o`},

		// nothing between PASSWORD and its value: the server reads one identifier or an identifier before a literal and
		// refuses the command (the roads row's run); the mask still covers the text where it lands
		{"nothing between: a dollar quote", "ALTER ROLE app PASSWORD$$Pw9nd$$", "Pw9nd", `ALTER ROLE app PASSWORD'<masked>'`},
		{"nothing between: a tagged dollar quote", "ALTER ROLE app PASSWORD$t$Pw9ndt$t$", "Pw9ndt", `ALTER ROLE app PASSWORD'<masked>'`},
		{"nothing between: an E'' literal", "ALTER ROLE app PASSWORDE'Pw9nde'", "Pw9nde", `ALTER ROLE app PASSWORD'<masked>'`},
		{"nothing between: a U& literal", "ALTER ROLE app PASSWORDU&'Pw9ndu'", "Pw9ndu", `ALTER ROLE app PASSWORD'<masked>'`},
		{"the pair: a bare value with a backslash-escaped space", `host=h password=Pw8\ bs dbname=d`, "Pw8", `host=h password=<masked> dbname=d`},
		{"the pair, a guard: a setting whose name holds the word keeps its value", `SET password_encryption = 'scram-sha-256'`, "",
			`SET password_encryption = 'scram-sha-256'`},

		// T-SQL's PASSWORD = in a double quote (a literal under SET QUOTED_IDENTIFIER OFF) or as N'...' (the form SSMS
		// scripts a login in): read to its close with the quote doubled inside, to the text's end when it never closes;
		// N and two quotes (that form inside a statement's literal) to the text's end
		{"T-SQL: a double-quoted password", `CREATE LOGIN app WITH PASSWORD = "Pw20 dqtail"`, "dqtail", `CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: a new and an old password, each double-quoted", `ALTER LOGIN app WITH PASSWORD = "Nw20 x9new" OLD_PASSWORD = "Od20 x9old"`, "x9",
			`ALTER LOGIN app WITH PASSWORD=<masked> OLD_PASSWORD=<masked>`},
		{"T-SQL: a double-quoted password in pg_cron's command", `SELECT cron.schedule('j', '0 0 * * *', 'CREATE LOGIN a WITH PASSWORD = "Pw20 crtl"')`, "crtl",
			`SELECT cron.schedule('j', '0 0 * * *', 'CREATE LOGIN a WITH PASSWORD=<masked>`},
		{"T-SQL: an N'' password, the options after it lost (the N a value run into a quote)", `CREATE LOGIN app WITH PASSWORD = N'Pw20 nx7', CHECK_POLICY = OFF`, "nx7",
			`CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: an N'' password with a doubled quote", `CREATE LOGIN app WITH PASSWORD = N'Pw20''n nq7'`, "nq7", `CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: an N'' password in pg_cron's command, its quotes doubled", `SELECT cron.schedule('j', '0 0 * * *', 'CREATE LOGIN a WITH PASSWORD = N''Pw20 ndx''')`, "ndx",
			`SELECT cron.schedule('j', '0 0 * * *', 'CREATE LOGIN a WITH PASSWORD=<masked>`},
		{"T-SQL: a double-quoted password with a doubled quote", `CREATE LOGIN app WITH PASSWORD = "Pw20""q dqd"`, "dqd", `CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: a double-quoted password that never closes", `CREATE LOGIN app WITH PASSWORD = "Pw20 opx; SELECT 1`, "opx", `CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"the pair, a named over-mask: a libpq value that opens with a double quote, read to its close", `host=h password="Pw20 lq9" dbname=d`, "",
			`host=h password=<masked> dbname=d`},

		// the T-SQL forms whose password no word rule reads, each cut from its word to the text's end: SECRET =, sp_addlogin,
		// sp_password (both passwords, in either quote, positional or named), OPENROWSET's positional form, OPENDATASOURCE
		{"T-SQL: a credential's SECRET", `CREATE CREDENTIAL c WITH IDENTITY = 'u', SECRET = 'Sc20 x'`, "Sc20", `CREATE CREDENTIAL c WITH IDENTITY = 'u', SECRET<masked>`},
		{"T-SQL: a credential's SECRET in a statement's literal", `SELECT dblink_exec('c', 'ALTER CREDENTIAL c WITH IDENTITY = ''u'', SECRET = ''Sc20 y''')`, "Sc20",
			`SELECT dblink_exec('c', 'ALTER CREDENTIAL c WITH IDENTITY = ''u'', SECRET<masked>`},
		{"T-SQL: a database scoped credential's SECRET",
			`CREATE DATABASE SCOPED CREDENTIAL c WITH IDENTITY = 'SHARED ACCESS SIGNATURE', SECRET = 'sv=2022&sig=Sc20sas'`, "Sc20sas",
			`CREATE DATABASE SCOPED CREDENTIAL c WITH IDENTITY = 'SHARED ACCESS SIGNATURE', SECRET<masked>`},
		{"T-SQL, a named over-mask: a name that ends in secret before '='", `SELECT count(*) FROM t WHERE is_secret = false AND id > 1`, "",
			`SELECT count(*) FROM t WHERE is_secret<masked>`},
		{"T-SQL: sp_addlogin's password", `EXEC sp_addlogin 'app', 'Al20pw'`, "Al20pw", `EXEC sp_addlogin<masked>`},
		{"T-SQL: sp_addlogin's named password", `EXEC sp_addlogin @loginame = 'app', @passwd = 'Al20nm'`, "Al20nm", `EXEC sp_addlogin<masked>`},
		{"T-SQL: sp_addlogin's password in double quotes", `EXEC sp_addlogin "app", "Al20 dq"`, "Al20", `EXEC sp_addlogin<masked>`},
		{"T-SQL: sp_addlogin in pg_cron's command, its quotes doubled", `SELECT cron.schedule('j', '0 0 * * *', 'EXEC sp_addlogin ''app'', ''Al20pq''')`, "Al20pq",
			`SELECT cron.schedule('j', '0 0 * * *', 'EXEC sp_addlogin<masked>`},
		{"T-SQL: sp_password's two passwords", `EXEC sp_password 'Old20pw', 'New20pw', 'app'`, "New20pw", `EXEC sp_password<masked>`},
		{"T-SQL: sp_password's passwords in double quotes", `EXEC sp_password "Old20 dq", "New20 dq"`, "New20", `EXEC sp_password<masked>`},
		{"T-SQL: sp_password's named passwords", `EXEC sp_password @old = 'Old20na', @new = 'New20na', @loginame = 'app'`, "New20na", `EXEC sp_password<masked>`},
		{"T-SQL: sp_password in pg_cron's command, its quotes doubled", `SELECT cron.schedule('j', '0 0 * * *', 'EXEC sp_password ''Old20pq'', ''New20pq''')`, "New20pq",
			`SELECT cron.schedule('j', '0 0 * * *', 'EXEC sp_password<masked>`},
		{"T-SQL: OPENROWSET's positional password", `SELECT * FROM OPENROWSET('SQLNCLI', 'srv'; 'sa'; 'Or20pw', 'SELECT 1')`, "Or20pw", `SELECT * FROM OPENROWSET<masked>`},
		{"T-SQL: OPENROWSET's positional password after a server with its port", `SELECT * FROM OPENROWSET('MSOLEDBSQL', 'srv,1433'; 'sa'; 'Or20pt', 'SELECT 1')`, "Or20pt",
			`SELECT * FROM OPENROWSET<masked>`},
		{"T-SQL: OPENROWSET's positional password in a statement's literal",
			`SELECT dblink_exec('c', 'SELECT * FROM OPENROWSET(''SQLNCLI'', ''srv''; ''sa''; ''Or20pq'', ''SELECT 1'')')`, "Or20pq",
			`SELECT dblink_exec('c', 'SELECT * FROM OPENROWSET<masked>`},
		{"T-SQL, a guard: OPENROWSET(BULK ...) with no ';' keeps its text", `SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x`, "",
			`SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x`},
		// the trigger reads a ';' only before the first ')' outside a quote - a ';' inside a quoted provider string still
		// counts - so OPENROWSET(BULK ...) keeps its text whatever follows its parenthesis
		{"T-SQL, a guard: OPENROWSET(BULK ...) and a later statement keep their text", `SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x; SELECT 1`, "",
			`SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x; SELECT 1`},
		{"T-SQL, a guard: OPENROWSET(BULK ...) with its statement's terminator keeps its text", `SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x;`, "",
			`SELECT * FROM OPENROWSET(BULK '/d/f.txt', SINGLE_CLOB) AS x;`},
		{"T-SQL: OPENROWSET's provider string, its ';' inside the quote", `SELECT * FROM OPENROWSET('MSDASQL', 'Driver={SQL Server};Server=s;UID=u;PWD=Or30ps x30pq', 'SELECT 1')`,
			"x30pq", `SELECT * FROM OPENROWSET<masked>`},
		{"T-SQL: OPENDATASOURCE's password with a blank, where the pair rule stops",
			`SELECT * FROM OPENDATASOURCE('SQLNCLI', 'Data Source=srv;User ID=sa;Password=Od20 ad7').db.dbo.t`, "ad7", `SELECT * FROM OPENDATASOURCE<masked>`},
		{"T-SQL: OPENDATASOURCE's password the pair rule reads",
			`SELECT * FROM OPENDATASOURCE('SQLNCLI', 'Data Source=srv;User ID=sa;Password=Od20pr').db.dbo.t`, "Od20pr", `SELECT * FROM OPENDATASOURCE<masked>`},

		// T-SQL's PASSWORD = 'a''b c': a plain-quoted value read with its quote doubled inside as well as libpq's backslash,
		// to the text's end when it never closes (inside a statement's literal the doubled quotes are masked to the end
		// already: a guard); libpq's backslash reading kept (a guard); a character glued to the closing quote (the comma
		// before the next option) is masked with the value, as the bare value's reading of the mark would take it at a
		// second pass
		{"T-SQL: a plain-quoted password with a doubled quote", `CREATE LOGIN app WITH PASSWORD = 'Pw25''q b25c'`, "b25c",
			`CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: a plain-quoted password with a doubled quote, an option after it", `ALTER LOGIN app WITH PASSWORD = 'Pw25''q b25p', CHECK_POLICY = OFF`,
			"b25p", `ALTER LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL: a plain-quoted password with a doubled quote that never closes", `CREATE LOGIN app WITH PASSWORD = 'Pw25''q b25o`, "b25o",
			`CREATE LOGIN app WITH PASSWORD=<masked>`},
		{"T-SQL, a guard: a doubled quote inside a statement's literal", `SELECT dblink_exec('c', 'ALTER LOGIN app WITH PASSWORD = ''Pw25''''q b25l''')`,
			"b25l", `SELECT dblink_exec('c', 'ALTER LOGIN app WITH PASSWORD=<masked>`},
		{"the pair: libpq's backslash-escaped quote in a quoted value, masked to the text's end", `host=h password='Pw25\' bk25' dbname=d`, "bk25",
			`host=h password=<masked>`},

		// more T-SQL forms whose password stands where no word rule reads it, each cut from its word to the text's end, at
		// the top level and in a statement's literal: sp_addlinkedsrvlogin's, sp_addapprole's and sp_setapprole's positional
		// password, sp_approlepassword's (its name's word would take the role's name as the value), and the passphrase of
		// ENCRYPTBYPASSPHRASE and DECRYPTBYPASSPHRASE; the cost, named: a name that holds one of the words loses the rest
		{"T-SQL: sp_addlinkedsrvlogin's positional password", `EXEC sp_addlinkedsrvlogin 'srv', 'false', NULL, 'rl', 'Lk25pw'`, "Lk25pw",
			`EXEC sp_addlinkedsrvlogin<masked>`},
		{"T-SQL: sp_addlinkedsrvlogin in a statement's literal",
			`SELECT dblink_exec('c', 'EXEC sp_addlinkedsrvlogin ''srv'', ''false'', NULL, ''rl'', ''Lk25pq''')`, "Lk25pq",
			`SELECT dblink_exec('c', 'EXEC sp_addlinkedsrvlogin<masked>`},
		{"T-SQL: sp_addapprole's positional password", `EXEC sp_addapprole 'ar', 'Ap25pw'`, "Ap25pw", `EXEC sp_addapprole<masked>`},
		{"T-SQL: sp_addapprole in a statement's literal", `SELECT dblink_exec('c', 'EXEC sp_addapprole ''ar'', ''Ap25pq''')`, "Ap25pq",
			`SELECT dblink_exec('c', 'EXEC sp_addapprole<masked>`},
		{"T-SQL: sp_setapprole's positional password", `EXEC sp_setapprole 'ar', 'Sa25pw'`, "Sa25pw", `EXEC sp_setapprole<masked>`},
		{"T-SQL: sp_setapprole in a statement's literal", `SELECT dblink_exec('c', 'EXEC sp_setapprole ''ar'', ''Sa25pq''')`, "Sa25pq",
			`SELECT dblink_exec('c', 'EXEC sp_setapprole<masked>`},
		{"T-SQL: sp_approlepassword's password", `EXEC sp_approlepassword 'ar', 'Ar25pw'`, "Ar25pw", `EXEC sp_approlepassword<masked>`},
		{"T-SQL: sp_approlepassword in a statement's literal", `SELECT dblink_exec('c', 'EXEC sp_approlepassword ''ar'', ''Ar25pq''')`, "Ar25pq",
			`SELECT dblink_exec('c', 'EXEC sp_approlepassword<masked>`},
		{"T-SQL: ENCRYPTBYPASSPHRASE's passphrase", `SELECT ENCRYPTBYPASSPHRASE('Ph25ep', 'data')`, "Ph25ep", `SELECT ENCRYPTBYPASSPHRASE<masked>`},
		{"T-SQL: ENCRYPTBYPASSPHRASE in a statement's literal", `SELECT dblink_exec('c', 'SELECT ENCRYPTBYPASSPHRASE(''Ph25eq'', ''data'')')`, "Ph25eq",
			`SELECT dblink_exec('c', 'SELECT ENCRYPTBYPASSPHRASE<masked>`},
		{"T-SQL: DECRYPTBYPASSPHRASE's passphrase", `SELECT CONVERT(varchar(50), DECRYPTBYPASSPHRASE('Ph25dp', enc)) FROM t`, "Ph25dp",
			`SELECT CONVERT(varchar(50), DECRYPTBYPASSPHRASE<masked>`},
		{"T-SQL: DECRYPTBYPASSPHRASE in a statement's literal",
			`SELECT dblink_exec('c', 'SELECT CONVERT(varchar(50), DECRYPTBYPASSPHRASE(''Ph25dq'', enc)) FROM t')`, "Ph25dq",
			`SELECT dblink_exec('c', 'SELECT CONVERT(varchar(50), DECRYPTBYPASSPHRASE<masked>`},
		{"T-SQL, a named over-mask: a name that holds one of the words", `SELECT decryptbypassphrase_calls FROM stats WHERE id = 1`, "",
			`SELECT decryptbypassphrase<masked>`},
		// a certificate's password (DECRYPTBYCERT's third argument) and a clear-text password compared with a hash
		// (PWDCOMPARE's first), each cut from its word to the text's end, at the top level and in a statement's literal
		{"T-SQL: DECRYPTBYCERT's certificate password", `SELECT CONVERT(varchar(50), DECRYPTBYCERT(CERT_ID('c1'), enc, N'Dc29cp')) FROM t`, "Dc29cp",
			`SELECT CONVERT(varchar(50), DECRYPTBYCERT<masked>`},
		{"T-SQL: DECRYPTBYCERT in a statement's literal", `SELECT dblink_exec('c', 'SELECT DECRYPTBYCERT(CERT_ID(''c1''), enc, N''Dc29cq'') FROM t')`, "Dc29cq",
			`SELECT dblink_exec('c', 'SELECT DECRYPTBYCERT<masked>`},
		{"T-SQL: PWDCOMPARE's clear-text password", `SELECT PWDCOMPARE(N'Pc29pw', h) FROM t`, "Pc29pw", `SELECT PWDCOMPARE<masked>`},
		{"T-SQL: PWDCOMPARE in a statement's literal",
			`SELECT dblink_exec('c', 'SELECT name FROM sys.sql_logins WHERE PWDCOMPARE(''Pc29pq'', password_hash) = 1')`, "Pc29pq",
			`SELECT dblink_exec('c', 'SELECT name FROM sys.sql_logins WHERE PWDCOMPARE<masked>`},

		// a dollar-quoted body right after an operator: the token read opens it ('@' and '#' are no part of a name, and
		// no rule reads the byte before a '$'), so [b] or [c] reads it as after any other byte (guards, green at the base)
		{"a guard: an untagged body right after '@'", `SELECT 1 WHERE j @$$ALTER ROLE app PASSWORD 'Op31at'$$`, "Op31at",
			`SELECT 1 WHERE j @$$ALTER ROLE app PASSWORD<masked>$$`},
		{"a guard: an untagged body right after '#'", `SELECT 1 WHERE j #$$ALTER ROLE app PASSWORD 'Op31hs'$$`, "Op31hs",
			`SELECT 1 WHERE j #$$ALTER ROLE app PASSWORD<masked>$$`},
		{"a guard: a tagged body right after '@'", `SELECT 1 WHERE j @$t$ALTER ROLE app PASSWORD 'Op31tg'$t$`, "Op31tg",
			`SELECT 1 WHERE j @$t$ALTER ROLE app PASSWORD<masked>`},

		// a call that takes a key or a password, a row a name - pgcrypto's every call that takes one as a literal, and
		// T-SQL's calls that take a certificate's or a key's password - each cut from its name to the text's end, the name
		// kept, when a literal opens inside the call before its first ')'
		{"a key-taking call: pgp_sym_encrypt", `SELECT pgp_sym_encrypt('data', 'Kc26a')`, "Kc26a", `SELECT pgp_sym_encrypt<masked>`},
		{"a key-taking call: pgp_sym_encrypt_bytea", `SELECT pgp_sym_encrypt_bytea(payload, 'Kc26b') FROM t`, "Kc26b",
			`SELECT pgp_sym_encrypt_bytea<masked>`},
		{"a key-taking call: pgp_sym_decrypt", `SELECT pgp_sym_decrypt(payload, 'Kc26c') FROM vault.items`, "Kc26c", `SELECT pgp_sym_decrypt<masked>`},
		{"a key-taking call: pgp_sym_decrypt_bytea", `SELECT pgp_sym_decrypt_bytea(payload, 'Kc26d') FROM t`, "Kc26d",
			`SELECT pgp_sym_decrypt_bytea<masked>`},
		{"a key-taking call: pgp_pub_decrypt", `SELECT pgp_pub_decrypt(msg, seckey, 'Kc26e') FROM t`, "Kc26e", `SELECT pgp_pub_decrypt<masked>`},
		{"a key-taking call: pgp_pub_decrypt_bytea", `SELECT pgp_pub_decrypt_bytea(msg, seckey, 'Kc26f') FROM t`, "Kc26f",
			`SELECT pgp_pub_decrypt_bytea<masked>`},
		{"a key-taking call: encrypt", `SELECT encrypt('data', 'Kc26g', 'aes')`, "Kc26g", `SELECT encrypt<masked>`},
		{"a key-taking call: decrypt", `SELECT decrypt(payload, 'Kc26h', 'aes') FROM t`, "Kc26h", `SELECT decrypt<masked>`},
		{"a key-taking call: encrypt_iv", `SELECT encrypt_iv('data', 'Kc26i', '0123456789abcdef', 'aes-cbc')`, "Kc26i", `SELECT encrypt_iv<masked>`},
		{"a key-taking call: decrypt_iv", `SELECT decrypt_iv(payload, 'Kc26j', iv, 'aes-cbc') FROM t`, "Kc26j", `SELECT decrypt_iv<masked>`},
		{"a key-taking call: hmac", `SELECT encode(hmac('data', 'Kc26k', 'sha256'), 'hex')`, "Kc26k", `SELECT encode(hmac<masked>`},
		{"a key-taking call: crypt", `SELECT crypt('Kc26l', gen_salt('bf'))`, "Kc26l", `SELECT crypt<masked>`},
		{"T-SQL, a key-taking call: DECRYPTBYCERT", `SELECT DECRYPTBYCERT(256, enc, N'Kc26m') FROM t`, "Kc26m", `SELECT DECRYPTBYCERT<masked>`},
		{"T-SQL, a key-taking call: DECRYPTBYASYMKEY", `SELECT DECRYPTBYASYMKEY(256, enc, N'Kc26n') FROM t`, "Kc26n", `SELECT DECRYPTBYASYMKEY<masked>`},
		{"T-SQL, a key-taking call: DECRYPTBYKEYAUTOCERT", `SELECT DECRYPTBYKEYAUTOCERT(256, N'Kc26o', enc) FROM t`, "Kc26o",
			`SELECT DECRYPTBYKEYAUTOCERT<masked>`},
		{"T-SQL, a key-taking call: DECRYPTBYKEYAUTOASYMKEY", `SELECT DECRYPTBYKEYAUTOASYMKEY(256, N'Kc26p', enc) FROM t`, "Kc26p",
			`SELECT DECRYPTBYKEYAUTOASYMKEY<masked>`},
		{"T-SQL, a key-taking call: SIGNBYCERT", `SELECT SIGNBYCERT(256, @msg, N'Kc26q')`, "Kc26q", `SELECT SIGNBYCERT<masked>`},
		{"T-SQL, a key-taking call: SIGNBYASYMKEY", `SELECT SIGNBYASYMKEY(256, @msg, N'Kc26r')`, "Kc26r", `SELECT SIGNBYASYMKEY<masked>`},
		// the call in pg_cron's command literal, a dollar-quoted key, a schema and upper case with a blank before '(', the
		// name in double quotes, the name at the text's start, a comment between the name and '(', a key after a nested call
		{"a key-taking call in a statement's literal", `SELECT cron.schedule('j', '0 2 * * *', 'SELECT pgp_sym_decrypt(payload, ''Kc26s'') FROM t')`,
			"Kc26s", `SELECT cron.schedule('j', '0 2 * * *', 'SELECT pgp_sym_decrypt<masked>`},
		{"a key-taking call: a dollar-quoted key", `SELECT pgp_sym_encrypt(data, $$Kc26t$$) FROM t`, "Kc26t", `SELECT pgp_sym_encrypt<masked>`},
		{"a key-taking call: a schema, upper case, a blank before its parenthesis", `SELECT Public.PGP_SYM_DECRYPT (payload, 'Kc26u') FROM t`,
			"Kc26u", `SELECT Public.PGP_SYM_DECRYPT<masked>`},
		{"a key-taking call: its name in double quotes", `SELECT "pgp_sym_decrypt"(payload, 'Kc26v') FROM t`, "Kc26v",
			`SELECT "pgp_sym_decrypt"<masked>`},
		{"a key-taking call at the text's start", `crypt('Kc26w', gen_salt('bf'))`, "Kc26w", `crypt<masked>`},
		{"a key-taking call: a comment before its parenthesis", `SELECT hmac/* k */('data', 'Kc26x', 'sha256')`, "Kc26x", `SELECT hmac<masked>`},
		{"a key-taking call: the key after a nested call", `SELECT pgp_sym_decrypt(dearmor(armored), 'Kc26y') FROM t`, "Kc26y",
			`SELECT pgp_sym_decrypt<masked>`},
		// the name right after a C-style escape of an E'...' literal (PostgreSQL 18's String Constants with C-Style
		// Escapes, its Table 4.1: \b \f \n \r \t, octal \o to \ooo, hexadecimal \xh and \xhh, \uxxxx and \Uxxxxxxxx):
		// the whole escape stands before the name as a blank would, so the call is cut
		{"a key-taking call after an E'' newline escape", `SELECT cron.schedule('j', '0 2 * * *', E'SELECT id,\npgp_sym_decrypt(payload, \'Ke26a\') FROM t')`,
			"Ke26a", `SELECT cron.schedule('j', '0 2 * * *', E'SELECT id,\npgp_sym_decrypt<masked>`},
		{"a key-taking call after an E'' octal escape", `SELECT E'x\012pgp_sym_decrypt(payload, \'Ke26b\')'`, "Ke26b", `SELECT E'x\012pgp_sym_decrypt<masked>`},
		{"a key-taking call after an E'' hexadecimal escape", `SELECT E'x\x0apgp_sym_decrypt(payload, \'Ke26c\')'`, "Ke26c", `SELECT E'x\x0apgp_sym_decrypt<masked>`},
		{"a key-taking call after an E'' 16-bit Unicode escape", `SELECT E'x\` + "u" + `000apgp_sym_decrypt(payload, \'Ke26d\')'`, "Ke26d",
			`SELECT E'x\` + "u" + `000apgp_sym_decrypt<masked>`},
		{"a key-taking call after an E'' 32-bit Unicode escape", `SELECT E'x\` + "U" + `0000000apgp_sym_decrypt(payload, \'Ke26e\')'`, "Ke26e",
			`SELECT E'x\` + "U" + `0000000apgp_sym_decrypt<masked>`},
		// the name right after an escape of a U&'...' literal (PostgreSQL 18's String Constants with Unicode Escapes:
		// the escape character and four hexadecimal digits, or it, '+' and six; the escape character a backslash, or the
		// one a UESCAPE clause after the literal names): the whole escape stands before the name as a blank would
		{"a key-taking call after a U&'' four-digit escape", `SELECT cron.schedule('j', '0 2 * * *', U&'SELECT id,\000Apgp_sym_decrypt(payload, ''Ku26a'') FROM t')`,
			"Ku26a", `SELECT cron.schedule('j', '0 2 * * *', U&'SELECT id,\000Apgp_sym_decrypt<masked>`},
		{"a key-taking call after a U&'' six-digit escape", `SELECT U&'x\+00000Apgp_sym_decrypt(payload, ''Ku26b'')'`, "Ku26b",
			`SELECT U&'x\+00000Apgp_sym_decrypt<masked>`},
		{"a key-taking call after a U&'' escape a UESCAPE clause names", `SELECT U&'x!000Apgp_sym_decrypt(payload, ''Ku26c'')' UESCAPE '!'`, "Ku26c",
			`SELECT U&'x!000Apgp_sym_decrypt<masked>`},
		{"a key-taking call after a U&'' six-digit escape a UESCAPE clause names", `SELECT U&'x!+00000Ahmac(payload, ''Ku26d'', ''sha256'')' UESCAPE '!'`,
			"Ku26d", `SELECT U&'x!+00000Ahmac<masked>`},
		// the named over-masks: any literal inside the call (the cipher's name beside a bound key), a nested call or a
		// comment inside it with no literal, and a name after 's' or 'k' (those two letters count as a boundary in both
		// copies, as in pwSignsBody)
		{"a key-taking call, a named over-mask: a bound key and a literal cipher name", `SELECT encode(hmac(payload, $1, 'sha256'), 'hex') FROM t`, "",
			`SELECT encode(hmac<masked>`},
		{"a key-taking call, a named over-mask: a nested call and no literal", `SELECT pgp_sym_decrypt(dearmor($1), $2) FROM t`, "",
			`SELECT pgp_sym_decrypt<masked>`},
		{"a key-taking call, a named over-mask: a name after 's' with a literal", `SELECT scrypt('pw', salt)`, "", `SELECT scrypt<masked>`},
		// and a name whose five characters before the call's name read as a U&'...' escape - a character that may be a
		// UESCAPE clause's escape character, then four hexadecimal digits: the clause stands after the literal, so the rule
		// cannot tell its character and takes any the clause may name
		{"a key-taking call, a named over-mask: a name that ends in a possible U&'' escape", `SELECT app_cafehmac(x, 'v') FROM t`, "",
			`SELECT app_cafehmac<masked>`},
		// guards: the bound key (a literal later in the text, after the call's close), a key from a column, a longer word
		// or a name after a letter, '_' or a digit, the name with no call, and a text cut inside the call before any literal
		{"a key-taking call, a guard: a bound key", `SELECT pgp_sym_decrypt(payload, $1) FROM vault.items WHERE id = 7 AND k = 'x'`, "",
			`SELECT pgp_sym_decrypt(payload, $1) FROM vault.items WHERE id = 7 AND k = 'x'`},
		{"a key-taking call, a guard: a key from a column", `SELECT pgp_sym_decrypt(t.payload, k.key_text::text) FROM t JOIN keys k USING (id)`, "",
			`SELECT pgp_sym_decrypt(t.payload, k.key_text::text) FROM t JOIN keys k USING (id)`},
		{"a key-taking call, a guard: longer words", `SELECT encrypted, decryption_id, reencrypt(x), my_hmac(y, 'x'), f2crypt('z') FROM t`, "",
			`SELECT encrypted, decryption_id, reencrypt(x), my_hmac(y, 'x'), f2crypt('z') FROM t`},
		{"a key-taking call, a guard: five hexadecimal digits before the name", `SELECT abeefcrypt('z'), x+0beefhmac(y, 'w') FROM t`, "",
			`SELECT abeefcrypt('z'), x+0beefhmac(y, 'w') FROM t`},
		{"a key-taking call, a guard: the names with no call", `SELECT 'use crypt or hmac here' AS note`, "", `SELECT 'use crypt or hmac here' AS note`},
		{"a key-taking call, a guard: a text cut inside the call before a literal", `SELECT pgp_sym_decrypt(payload, `, "",
			`SELECT pgp_sym_decrypt(payload, `},

		// a private key block: its body masked, its BEGIN line kept without its closing dashes (so no later rule reads it as
		// a block's start) and its END line kept (an encrypted block's Proc-Type and DEK-Info lines hold single dashes; a PGP
		// private key block too); one the text ends inside, to the end; one whose body
		// meets '--' before its END line, from its BEGIN line to the text's end (a named over-mask); two blocks each; a
		// public key kept
		{"a private key block", "SELECT '-----BEGIN PRIVATE KEY-----\nMIIEvKb26a\n-----END PRIVATE KEY-----' AS k", "Kb26a",
			`SELECT '-----BEGIN PRIVATE KEY<masked>-----END PRIVATE KEY-----' AS k`},
		{"a private key block, encrypted", "NOTICE:  key loaded -----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,0A1B\n\nMIIEpKb26b\n-----END RSA PRIVATE KEY----- done",
			"Kb26b", `NOTICE:  key loaded -----BEGIN RSA PRIVATE KEY<masked>-----END RSA PRIVATE KEY----- done`},
		{"a PGP private key block", "SELECT dearmor('-----BEGIN PGP PRIVATE KEY BLOCK-----\nVersion: x\n\nlQOYBKb26c\n=AbCd\n-----END PGP PRIVATE KEY BLOCK-----')",
			"Kb26c", `SELECT dearmor('-----BEGIN PGP PRIVATE KEY BLOCK<masked>-----END PGP PRIVATE KEY BLOCK-----')`},
		{"a private key block the text ends inside", "SELECT '-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEKb26d", "Kb26d", `SELECT '-----BEGIN EC PRIVATE KEY<masked>`},
		{"a private key block, a named over-mask: '--' before its END line", "SELECT '-----BEGIN PRIVATE KEY-----\nMIIEvKb26e' AS k -- loaded\nFROM t",
			"Kb26e", `SELECT '-----BEGIN PRIVATE KEY<masked>`},
		{"two private key blocks", "SELECT '-----BEGIN PRIVATE KEY-----\nAAAKb26f\n-----END PRIVATE KEY-----', '-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlKb26g\n-----END OPENSSH PRIVATE KEY-----'",
			"Kb26", `SELECT '-----BEGIN PRIVATE KEY<masked>-----END PRIVATE KEY-----', '-----BEGIN OPENSSH PRIVATE KEY<masked>-----END OPENSSH PRIVATE KEY-----'`},
		{"a private key block, a guard: a public key", "SELECT '-----BEGIN PUBLIC KEY-----\nMFkwEwYH\n-----END PUBLIC KEY-----' AS pub", "",
			"SELECT '-----BEGIN PUBLIC KEY-----\nMFkwEwYH\n-----END PUBLIC KEY-----' AS pub"},
	}, append(pwdCensusForms(), pwdCmdLineForms()...)...)
}

// pwdCmdLineForms are a password on a SQL Server client tool's command line - sqlcmd's, bcp's and osql's -P (or /P) -
// cut from the first such switch after the tool's name to the text's end, the name and the switches before it kept: at
// the top level, in a COPY ... PROGRAM literal and in a pg_cron command; and the guards a -P that is no password
// (psql's -P is its --pset) and a tool named with no -P, kept whole.
func pwdCmdLineForms() []pwdForm {
	return []pwdForm{
		{"command line: sqlcmd's -P at the top level", `sqlcmd -S srv1 -d app -U sa -P Cm34tp -Q "SELECT 1"`, "Cm34tp",
			`sqlcmd -S srv1 -d app -U sa -P<masked>`},
		{"command line: bcp's -P in a COPY ... PROGRAM literal", `COPY t FROM PROGRAM 'bcp app.dbo.t out /dev/stdout -c -S srv1 -U sa -P Cm34cp'`, "Cm34cp",
			`COPY t FROM PROGRAM 'bcp app.dbo.t out /dev/stdout -c -S srv1 -U sa -P<masked>`},
		{"command line: osql's /P in a pg_cron command", `SELECT cron.schedule('nightly', '0 2 * * *', $$COPY t FROM PROGRAM 'osql /S srv1 /U sa /P Cm34cr /Q "SELECT 1"'$$)`, "Cm34cr",
			`SELECT cron.schedule('nightly', '0 2 * * *', $$COPY t FROM PROGRAM 'osql /S srv1 /U sa /P<masked>`},
		{"command line: a -P glued to its value", `sqlcmd -S srv1 -U sa -PCm34gl -Q "SELECT 1"`, "Cm34gl", `sqlcmd -S srv1 -U sa -P<masked>`},
		{"command line: the tool's name in capitals, with its .EXE", `SQLCMD.EXE -S srv1 -U sa -P Cm34up`, "Cm34up", `SQLCMD.EXE -S srv1 -U sa -P<masked>`},
		{"command line: two -P, the cut from the first (the two copies end the kept part at the same switch)",
			`sqlcmd -S a -U u -P Cm34f1 -Q "x"; sqlcmd -S b -U u -P Cm34f2`, "Cm34f", `sqlcmd -S a -U u -P<masked>`},
		// a secret between the tool's name and its switch: the command line's cut keeps the text before the switch, so the
		// forms cut from their word are cut first; and a name that holds a tool's name ('nosql') is no shield for one
		{"command line: a key-taking call before the switch", `sqlcmd -S srv1 -Q "SELECT pgp_sym_encrypt(x, 'Cb35ka')" -U sa -P Cb35kb`, "Cb35k",
			`sqlcmd -S srv1 -Q "SELECT pgp_sym_encrypt<masked>`},
		{"command line: a certificate's password before the switch", `sqlcmd -S srv1 -Q "SELECT DECRYPTBYCERT(256, c, N'Cb35ca')" -U sa -P Cb35cb`, "Cb35c",
			`sqlcmd -S srv1 -Q "SELECT DECRYPTBYCERT<masked>`},
		{"command line: SECRET = before the switch", `sqlcmd -S srv1 -Q "CREATE CREDENTIAL c WITH IDENTITY = 'u', SECRET = 'Cb35sa'" -U sa -P Cb35sb`, "Cb35s",
			`sqlcmd -S srv1 -Q "CREATE CREDENTIAL c WITH IDENTITY = 'u', SECRET<masked>`},
		{"command line: sp_addlogin before the switch", `sqlcmd -S srv1 -Q "EXEC sp_addlogin 'u', 'Cb35aa'" -U sa -P Cb35ab`, "Cb35a",
			`sqlcmd -S srv1 -Q "EXEC sp_addlogin<masked>`},
		{"command line: a key-taking call between a name that holds a tool's and a path that opens with /p", `SELECT 'nosql', pgp_sym_encrypt(d, 'Cb35na'), '/pgdata/x'`, "Cb35n",
			`SELECT 'nosql', pgp_sym_encrypt<masked>`},
		{"command line: the switch before a key-taking call", `sqlcmd -S srv1 -U sa -P Cb35pa -Q "SELECT pgp_sym_encrypt(x, 'Cb35pb')"`, "Cb35p",
			`sqlcmd -S srv1 -U sa -P<masked>`},
		{"command line: a lone '-' before the switch", `sqlcmd -S srv1 - -P Cm34ld`, "Cm34ld", `sqlcmd -S srv1 - -P<masked>`},
		{"command line: a -P after a quote", `sqlcmd -S srv1 -U sa "-P" Cm34qt`, "Cm34qt", `sqlcmd -S srv1 -U sa "-P<masked>`},
		{"a guard: psql's -P (its --pset) is no password", `psql -h h1 -U u -P pager=off -c 'SELECT 1'`, "",
			`psql -h h1 -U u -P pager=off -c 'SELECT 1'`},
		{"a guard: sqlcmd named with no -P (a trusted login)", `sqlcmd -S srv1 -E -Q "SELECT 1"`, "", `sqlcmd -S srv1 -E -Q "SELECT 1"`},
		{"a guard: bcp named with no -P in a COPY ... PROGRAM literal", `COPY t FROM PROGRAM 'bcp app.dbo.t out /dev/stdout -c -S srv1 -T'`, "",
			`COPY t FROM PROGRAM 'bcp app.dbo.t out /dev/stdout -c -S srv1 -T'`},
		{"a guard: a switch that starts with -P's letters inside a word is no switch", `sqlcmd -S srv1 -E -i D:/sql/x-Pq.sql`, "",
			`sqlcmd -S srv1 -E -i D:/sql/x-Pq.sql`},
		{"a named cost: sqlcmd's -p (its statistics) is read as -P, case is not read", `sqlcmd -S srv1 -E -p -Q "SELECT 1"`, "",
			`sqlcmd -S srv1 -E -p<masked>`},
		// a word after a blank or a quote that opens with /p is read as the /P switch, a path too:
		// a command that holds no password loses its rest from there
		{"a named cost: a path that opens with /p after bcp's name (/pgdata)", `COPY t FROM PROGRAM 'bcp app.dbo.t out /pgdata/t.dat -c -S srv1 -T'`, "",
			`COPY t FROM PROGRAM 'bcp app.dbo.t out /p<masked>`},
		{"a named cost: a path that opens with /P after sqlcmd's name (/Projects)", `sqlcmd -S srv1 -E -i /Projects/x.sql`, "",
			`sqlcmd -S srv1 -E -i /P<masked>`},
	}
}

// pwdCensusForms are the T-SQL functions and procedures whose page shows a password argument (Microsoft's own pages,
// read from the cryptographic functions', the security functions' and the security procedures' lists), each cut from
// its name to the text's end: at the top level, and inside a statement's literal (its quotes doubled).
func pwdCensusForms() []pwdForm {
	var out []pwdForm
	for _, c := range []struct{ name, head, word, args, secret string }{
		{"DECRYPTBYASYMKEY's key password", "SELECT CONVERT(varchar(50), ", "DECRYPTBYASYMKEY", "(ASYMKEY_ID('k1'), enc, N'Ca33ak')) FROM t", "Ca33ak"},
		{"DECRYPTBYKEYAUTOASYMKEY's key password", "SELECT CONVERT(varchar(50), ", "DECRYPTBYKEYAUTOASYMKEY", "(ASYMKEY_ID('k1'), N'Ca33aa', enc)) FROM t", "Ca33aa"},
		{"DECRYPTBYKEYAUTOCERT's certificate password", "SELECT CONVERT(varchar(50), ", "DECRYPTBYKEYAUTOCERT", "(CERT_ID('c1'), N'Ca33ac', enc)) FROM t", "Ca33ac"},
		{"SIGNBYASYMKEY's key password", "SELECT ", "SIGNBYASYMKEY", "(ASYMKEY_ID('k1'), @t, N'Ca33sa')", "Ca33sa"},
		{"SIGNBYCERT's certificate password", "SELECT ", "SIGNBYCERT", "(CERT_ID('c1'), @t, N'Ca33sc')", "Ca33sc"},
		{"PWDENCRYPT's password", "SELECT ", "PWDENCRYPT", "(N'Ca33pe')", "Ca33pe"},
		{"CERTPRIVATEKEY's decryption password", "SELECT ", "CERTPRIVATEKEY", "(CERT_ID('c1'), N'Ca33ep', N'Ca33dp')", "Ca33dp"},
		{"sp_change_users_login's positional password", "EXEC ", "sp_change_users_login", " 'Auto_Fix', 'u1', NULL, 'Ca33cu'", "Ca33cu"},
		{"sp_control_dbmasterkey_password's positional password", "EXEC ", "sp_control_dbmasterkey_password", " N'db1', N'Ca33mk', N'add'", "Ca33mk"},
		{"sp_xp_cmdshell_proxy_account's password", "EXEC ", "sp_xp_cmdshell_proxy_account", " 'DOM_u1', 'Ca33xp'", "Ca33xp"},
	} {
		text := c.head + c.word + c.args
		out = append(out,
			pwdForm{"T-SQL: " + c.name, text, c.secret, c.head + c.word + "<masked>"},
			pwdForm{"T-SQL: " + c.name + " in a statement's literal", `SELECT dblink_exec('c', '` + strings.ReplaceAll(text, "'", "''") + `')`, c.secret,
				`SELECT dblink_exec('c', '` + c.head + c.word + "<masked>"})
	}
	return out
}

// TestPasswordFormsMaskText: each text through the Go twin of the password mask (maskText, the log readers' mask)
// gives back exactly its want - no planted value, the rest of the text as the form says.
func TestPasswordFormsMaskText(t *testing.T) {
	for _, f := range pwdForms() {
		got := maskText(f.text)
		if f.secret != "" && strings.Contains(got, f.secret) {
			t.Errorf("PWDFORMS go %s: red - the value stands: %q", f.name, got)
			continue
		}
		if got != f.want {
			t.Errorf("PWDFORMS go %s: red - %q, want %q", f.name, got, f.want)
		}
		if again := maskText(got); again != got {
			t.Errorf("PWDFORMS go %s: red - a second pass changes it: %q", f.name, again)
		}
	}
}

// TestSignsBodyLeavesIOut: a quoted value of signs reads i and I as signs, as it reads s and k, so a folding partner
// of i that only one copy adds (the dotless i and the dotted I under a Turkish collation) makes no letter in either.
func TestSignsBodyLeavesIOut(t *testing.T) {
	re := regexp.MustCompile(`(?i)^` + pwSignsBody + `'$`)
	for _, v := range []string{`', i, '`, `', I, '`, "', ı, '", "', İ, '", `', s, '`, `', k, '`} {
		if !re.MatchString(v) {
			t.Errorf("SIGNSI: red - %q is not read as a value of signs", v)
		}
	}
	if re.MatchString(`', a, '`) {
		t.Errorf("SIGNSI: red - a letter is read as a sign")
	}
}

// TestPairCutTextTakenByTheToCloseRule: WHICH rule first takes a text cut before its quotes are even:
// the pair rule's alternative of a value that runs into a
// quote (pwToCloseRE, then the first token after the quote that no closed value keeps, then the text to its end) - at
// the pair's own start no alternative listed before it matches, it takes the text to its end, and the whole rule's
// match is that span. The rule with that alternative alone taken out leaves the value's next literal readable, so no
// other rule backs it: a mutant of that alternative alone turns this row red (the round's mutant leg shows it).
func TestPairCutTextTakenByTheToCloseRule(t *testing.T) {
	alt := "|" + pwToCloseRE + `'` + pwSepRE
	if !strings.HasSuffix(pwPairEndRE, alt) {
		t.Fatalf("CUTRULE: red - the value-runs-into-a-quote alternative is not pwPairEndRE's last; the row reads it there")
	}
	earlier := strings.TrimSuffix(pwPairEndRE, alt)
	earlierAt := regexp.MustCompile(`(?i)` + pwPairNameRE + `(?:` + earlier + `)`)
	toCloseAt := regexp.MustCompile(`(?i)` + pwPairNameRE + pwToCloseRE + `'` + pwSepRE + pwNotKeepGo + `(?:.|\n)*$`)
	without := regexp.MustCompile(`(?i)` + pwPairNameRE + `(` + earlier + `|` + strings.TrimPrefix(pwPairStopRE, `(?:.|\n)*$|`))
	for _, c := range []struct{ name, text, value string }{
		{"an empty value at the literal's close, the text cut inside the next literal", "SELECT dblink_connect(concat('host=h password=', lower('my Jn29sc", "Jn29sc"},
		{"a value whole inside its literal, the text cut inside the next literal", "SELECT concat('host=h password=ab', lower('Jn29 cutw", "cutw"},
	} {
		at := toCloseAt.FindStringIndex(c.text)
		if at == nil || at[1] != len(c.text) {
			t.Errorf("CUTRULE %s: red - the value-runs-into-a-quote alternative does not take the text to its end (%v)", c.name, at)
			continue
		}
		if e := earlierAt.FindStringIndex(c.text); e != nil && e[0] == at[0] {
			t.Errorf("CUTRULE %s: red - an alternative listed before it takes the text first: %q", c.name, c.text[e[0]:e[1]])
		}
		if w := maskConnRE.FindStringIndex(c.text); w == nil || w[0] != at[0] || w[1] != len(c.text) {
			t.Errorf("CUTRULE %s: red - the whole rule's match %v is not that alternative's %v", c.name, w, at)
		}
		if got := without.ReplaceAllString(c.text, "${1}=<masked>"); !strings.Contains(got, c.value) {
			t.Errorf("CUTRULE %s: red - with that alternative taken out another rule still masks the value (%q): the row names no rule", c.name, got)
		}
	}
}

// TestPairCopiesDifferInTheKeepListAlone: the pair rule's Go copy is the server's with the keep list's S of AS and the
// first character of AS's name read without case folding, and nothing else.
func TestPairCopiesDifferInTheKeepListAlone(t *testing.T) {
	if pwNotKeepGo == pwNotKeepSQL || strings.Count(pwPairREGo, pwNotKeepGo) != 1 ||
		strings.Replace(pwPairREGo, pwNotKeepGo, pwNotKeepSQL, 1) != pwPairRE {
		t.Errorf("PAIRCOPIES: red - the pair rule's Go copy differs from the server's outside the keep list")
	}
}

// TestPasswordFormsMaskSQL (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): each text
// through maskSQL, run by the server as the collector sends it, gives back the same exact want as the Go twin, on every
// server of the list.
func TestPasswordFormsMaskSQL(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("PWDFORMS connect: %v", err)
		}
		var ver string
		_ = conn.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		for _, f := range pwdForms() {
			var got string
			if err := conn.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), f.text).Scan(&got); err != nil {
				t.Errorf("PWDFORMS sql %s %s: %v", ver, f.name, err)
				continue
			}
			if f.secret != "" && strings.Contains(got, f.secret) {
				t.Errorf("PWDFORMS sql %s %s: red - the value stands: %q", ver, f.name, got)
				continue
			}
			if got != f.want {
				t.Errorf("PWDFORMS sql %s %s: red - %q, want %q", ver, f.name, got, f.want)
			}
			t.Logf("PWDFORMS sql %s %s: %q", ver, f.name, got)
		}
		_ = conn.Close(ctx)
		cancel()
	}
}

// TestRefusedPasswordCommandEventNotStored, a guard: the server's own message for the refused command ('syntax error at
// or near "<the word>"') is an ERROR the log reader stores no event for (the SQL error classes are not read), so on the
// log road the message that quotes the word is never stored; its STATEMENT line goes with it.
func TestRefusedPasswordCommandEventNotStored(t *testing.T) {
	text := "2026-12-06 10:00:00 UTC:[local]:app@shop:[4321]:ERROR:  syntax error at or near \"Pw4bareSecret\" at character 36\n" +
		"2026-12-06 10:00:00 UTC:[local]:app@shop:[4321]:STATEMENT:  CREATE ROLE pwdforms_r LOGIN PASSWORD Pw4bareSecret\n"
	parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parsed {
		t.Errorf("PWDFORMS log: red - the refused command's error is stored as a %s event (detail %q, statement %q)", p.Kind, p.Detail, p.Statement)
	}
}

// TestLogEventKeyOverThePasswordMask: a log event's key is md5 over its first line, and a statement's first line can
// hold a password the statement column masks ('duration: ... statement: ALTER ROLE ... PASSWORD ...'): the key is made
// over that line with the password mask applied, so no key is a digest of an unmasked password - and over the settings
// mask too, where both apply. A first line the mask leaves keeps the key it always had.
func TestLogEventKeyOverThePasswordMask(t *testing.T) {
	text := "2026-12-06 10:00:00 UTC:[local]:app@shop:[4321]:LOG:  duration: 1.000 ms  statement: ALTER ROLE app PASSWORD 'Pk1secret'\n" +
		"2026-12-06 10:00:01 UTC:[local]:app@shop:[4322]:LOG:  duration: 1.000 ms  statement: ALTER ROLE app PASSWORD 'Pk2secret'; SET app.api_token = 'Pk2tok'\n" +
		"2026-12-06 10:00:02 UTC:[local]:app@shop:[4323]:LOG:  duration: 1.000 ms  statement: SELECT 1\n"
	parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 3 {
		t.Fatalf("PWDKEY: %d events parsed, want 3", len(parsed))
	}
	for _, p := range parsed {
		r := logEventRow(p, "serverlog", "f")
		applySettingsMask([]Row{r}, "on")
		key, _ := r["event_key"].(string)
		raw := logEventKey(string(p.Kind), "f", p.Key)
		masked, _ := maskCoveredSettings(maskText(p.Key))
		want := logEventKey(string(p.Kind), "f", masked)
		switch {
		case p.PID == 4323 && key != raw:
			t.Errorf("PWDKEY: red - the plain line's key changed: %s, want %s", key, raw)
		case p.PID != 4323 && key == raw:
			t.Errorf("PWDKEY: red - pid %d's key is md5 over its first line with the password in it", p.PID)
		case key != want:
			t.Errorf("PWDKEY: red - pid %d's key is %s, want the key over its masked first line %s", p.PID, key, want)
		}
	}
}

// TestStoredLogEventKeysOverThePasswordMaskUnderOff (PGVIGIL_REPO_DSN): under mask_settings off, at the instance's first
// migrate (no record of its settings), a stored event whose text holds what the password mask reads - its key made by
// v0.3.0 or v0.3.1 over a raw first line that may hold the password - takes a key made of its stored columns, and an
// event that stores no text a key made of no line; an event with a plain statement keeps its key; once the record
// stands a migrate changes no key.
func TestStoredLogEventKeysOverThePasswordMaskUnderOff(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwdkey-off")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	seed := []struct {
		pid       int
		stmt, det any
		rekey     bool
	}{
		{701, "ALTER ROLE app PASSWORD '<masked>'", nil, true},
		{702, "SELECT dblink_connect('host=h password=<masked> dbname=d')", nil, true},
		{703, "SELECT 1", nil, false},
		{704, nil, nil, true},
	}
	for _, s := range seed {
		seedRekeyRow(ctx, t, conn, id, s.pid, at, "slow", s.stmt, s.det, "raw-"+strconv.Itoa(s.pid))
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"}); err != nil {
		t.Fatalf("PWDKEYOFF: red - the rewrite failed: %v", err)
	}
	for _, s := range seed {
		key, _ := storedRekey(ctx, t, conn, id, s.pid)
		switch {
		case s.rekey && key == "raw-"+strconv.Itoa(s.pid):
			t.Errorf("PWDKEYOFF: red - pid %d keeps the key read over its raw first line", s.pid)
		case !s.rekey && key != "raw-"+strconv.Itoa(s.pid):
			t.Errorf("PWDKEYOFF: red - pid %d's plain statement had its key changed (%s)", s.pid, key)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
	  VALUES ($1, 'full', 'off', 'migrate')`, id); err != nil {
		t.Fatal(err)
	}
	seedRekeyRow(ctx, t, conn, id, 705, at.Add(time.Minute), "slow", nil, nil, "reader-705")
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"})
	if err != nil || again.LogEvents != 0 {
		t.Errorf("PWDKEYOFF: red - once the record stands the rewrite changed %d log events (err %v), want 0", again.LogEvents, err)
	}
}

// TestPasswordFormsStoredCronRewrite (PGVIGIL_REPO_DSN): pg_cron text a v0.3.0 or v0.3.1 collector stored raw - a job
// and a failed run holding each form, the run's message the server's own for the refused command - rewritten by
// migrate under full: no stored row holds a planted value, a run's message beside a command that names a password is
// '<masked>' whole (the server's message can quote any word of it), a run's message beside a command that names none
// keeps its text, and a second call changes nothing.
func TestPasswordFormsStoredCronRewrite(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwdforms-cron")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	var secrets []string
	n := 0
	for _, f := range pwdForms() {
		if f.secret == "" || strings.HasPrefix(f.name, "control") {
			continue
		}
		n++
		secrets = append(secrets, f.secret)
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen) VALUES ($1, 'pg_cron', $2, $3, $4, $3)`,
			id, n, at, f.text); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
		  VALUES ($1, 'pg_cron', $2, $2, $3, 'failed', $4, $5, $5, $5)`, id, n, f.text, `ERROR:  syntax error at or near "`+f.secret+`"`, at); err != nil {
			t.Fatal(err)
		}
	}
	const plainMsg = `ERROR:  relation "app_queue" does not exist`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
	  VALUES ($1, 'pg_cron', 900, 900, 'SELECT app_refresh()', 'failed', $2, $3, $3, $3)`, id, plainMsg, at); err != nil {
		t.Fatal(err)
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatalf("PWDFORMS cron: red - the rewrite failed: %v", err)
	}
	for _, s := range secrets {
		var held int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND (strpos(coalesce(command, ''), $2) > 0 OR strpos(coalesce(return_message, ''), $2) > 0))`,
			id, s).Scan(&held)
		if held != 0 {
			t.Errorf("PWDFORMS cron: red - %d stored pg_cron rows hold %q", held, s)
		}
	}
	var withheld, plainKept int64
	_ = conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE return_message = '<masked>' AND run_id < 900), count(*) FILTER (WHERE return_message = $2 AND run_id = 900)
	  FROM pgvigil.job_runs WHERE instance_id = $1`, id, plainMsg).Scan(&withheld, &plainKept)
	if withheld != int64(n) || plainKept != 1 {
		t.Errorf("PWDFORMS cron: red - %d of %d runs' messages beside a command that names a password read '<masked>', and the plain run's message kept %d (want 1)",
			withheld, n, plainKept)
	}
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil || again.Jobs+again.Runs != 0 {
		t.Errorf("PWDFORMS cron: red - the second call changed %d jobs and %d runs (err %v), want 0", again.Jobs, again.Runs, err)
	}
}

// TestCronMessageSQLBesideAURLCommand (PGVIGIL_REPO_DSN, the server only evaluates the expression; skipped without):
// the collector's read of a pg_cron run's message, cronMessageSQL run by the server, withholds the message beside a
// command whose password sits in a URL, as beside one that names PASSWORD - the server's message can quote the URL's
// password; a URL with no password is a command the password pass picks (its '://'), so its message is withheld too,
// and a command with no word of the pick keeps its message (TestCronMessageBesideEveryPickWord).
func TestCronMessageSQLBesideAURLCommand(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	const plainMsg = `ERROR:  relation "app_queue" does not exist`
	for _, c := range []struct{ name, cmd, msg, want string }{
		{"a postgres:// URL's password", `SELECT dblink_exec('` + pwdURL("postgresql", "app", "Cm1url", "db/app") + `', 'VACUUM')`,
			`ERROR:  could not establish connection: "Cm1url"`, "<masked>"},
		{"a URL of another scheme", `SELECT http_get('` + pwdURL("https", "app", "Cm2url", "api.example/x") + `')`,
			`ERROR:  syntax error at or near "Cm2url"`, "<masked>"},
		{"PASSWORD, the control", `ALTER ROLE app PASSWORD Cm3bare`, `ERROR:  syntax error at or near "Cm3bare"`, "<masked>"},
		{"a URL with no password (the pick's '://')", `SELECT dblink_exec('postgresql://app` + "@" + `db/app', 'VACUUM')`, plainMsg, "<masked>"},
		{"a command with no word of the pick, a guard", `SELECT app_refresh()`, plainMsg, plainMsg},
		// a key-taking call: its literal key (the server's message can quote it), and a key from a column - the pick reads
		// the call's name and its parenthesis, so that message is withheld too (a named cost); a private key block in a
		// message beside a plain command is masked by the message's own mask
		{"a pgcrypto call's literal key", `SELECT pgp_sym_decrypt(payload, 'Cm4key') FROM vault.items`, `ERROR:  syntax error at or near "Cm4key"`, "<masked>"},
		{"a pgcrypto call with a key from a column, the named cost", `SELECT pgp_sym_decrypt(payload, k.key_text) FROM t JOIN keys k USING (id)`, plainMsg, "<masked>"},
		{"a private key block in a message beside a plain command", `SELECT app_refresh()`,
			"NOTICE:  key loaded -----BEGIN PRIVATE KEY-----\nMIIECm5key\n-----END PRIVATE KEY-----", "NOTICE:  key loaded -----BEGIN PRIVATE KEY<masked>-----END PRIVATE KEY-----"},
	} {
		var got string
		if err := conn.QueryRow(ctx, `SELECT `+cronMessageSQL("$1::text", "$2::text"), c.cmd, c.msg).Scan(&got); err != nil {
			t.Errorf("CRONMSG %s: %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("CRONMSG %s: red - the message reads %q, want %q", c.name, got, c.want)
		}
	}
}

// TestPwdFormEscapesHoldTheirBackslash: a row named for an octal, a hex or a Unicode escape, or for a doubled backslash,
// holds a backslash in its text. An editor that decodes an escape it is handed leaves a row whose name says what its
// text no longer holds (a Unicode escape row lost its input so once); this guard reads every row of
// pwdForms by its name. A GUARD, green when written: its red is a planted row's (a row so named with no backslash).
func TestPwdFormEscapesHoldTheirBackslash(t *testing.T) {
	named := regexp.MustCompile(`(?i)(octal|hex|unicode) escape|doubled backslash`)
	n := 0
	for _, f := range pwdForms() {
		if !named.MatchString(f.name) {
			continue
		}
		n++
		if strings.IndexByte(f.text, 0x5c) < 0 {
			t.Errorf("ESCAPEROW: red - %q is named for an escape and its text holds no backslash: %q", f.name, f.text)
		}
	}
	if n == 0 {
		t.Errorf("ESCAPEROW: red - no row of pwdForms is named for an escape: the guard reads nothing")
	}
}
