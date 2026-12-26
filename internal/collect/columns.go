package collect

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// viewColumns returns the column names of a relation (a catalog view, an
// extension view), so a collection can adapt its SELECT to what this server
// version and extension version actually expose instead of guessing from
// server_version_num.
func viewColumns(ctx context.Context, conn *pgx.Conn, relation string) (map[string]bool, error) {
	rows, err := conn.Query(ctx, `SELECT a.attname FROM pg_attribute a WHERE a.attrelid = to_regclass($1) AND a.attnum > 0 AND NOT a.attisdropped`, relation)
	if err != nil {
		return nil, fmt.Errorf("columns of %s: %w", relation, err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols[c] = true
	}
	return cols, rows.Err()
}

// col returns "<alias>.<name>" when the column exists, else a typed NULL, so
// the result always carries the same column set for the repository.
func col(cols map[string]bool, alias, name, typ string) string {
	if cols[name] {
		return alias + "." + name
	}
	return "NULL::" + typ
}

// maskSQL wraps a query-text expression so a password literal never leaves the
// target: CREATE/ALTER ROLE|USER ... PASSWORD '...', IDENTIFIED BY '...', and a
// connection-string password=... inside the text. pg_stat_statements normalises
// constants in DML but keeps utility statements verbatim, so this applies to
// pg_stat_activity.query and pg_stat_statements.query alike.
//
// More forms, the same in maskText (logs.go), each masking more than the value where it cannot tell where the value
// ends: PASSWORD or IDENTIFIED BY before a dollar-quoted literal, or before an E'...' literal that holds a backslash
// before its close, is masked from that literal to the end of the text (pwDollarRE, pwEStringRE); before a U&'...'
// literal the literal is masked as a quoted one is; a URL's password, of any scheme, is masked from the user's ':' to
// the last '@' of its line, since a password may hold an '@' or a space (pwURLRE); and in a text that names CREATE or ALTER and a role, a user or a group (pwRoleHeadSQL),
// a PASSWORD followed by anything but a quote, a $n parameter or NULL - a word the server refuses, which pg_cron's
// command, a session's last statement and the log still keep - is masked from there to the end of the text.
//
// Between the word and its value every pattern reads what the server's lexer reads there (pwSepRE): white space, or
// none before a literal; the word may be the option name "password" in double quotes; a comment after the word masks
// the rest of the text (pwCommentRE). A connection pair is read as libpq reads it (pwPairRE), with T-SQL's double-quoted
// and N'...' values and its doubled quote, and a value joined to the next part by || masked to the end; the T-SQL forms
// whose password no word rule reads, and the calls that take a key or a password with a literal inside the call, are
// cut from their word to the end (pwTSQLRE, pwKeyCallRE); a private key block is masked whole (pwKeyBlockRE,
// pwKeyBlockOpenRE).
//
// Every pattern and replacement is sent as sqlLit writes it, so a server whose standard_conforming_strings is off reads
// each one as one that has it on does.
//
// The word rules run on the token read (masktoken.go: maskWordsSQL, the twin of maskWords) - a word is read with each
// quote of the text known to open or close a literal, a quoted identifier, a dollar-quoted body or a comment - and only
// on a text that holds one of the words; the pair and URL rules then run on the whole text as before.
func maskSQL(expr string) string {
	return maskSQLBound(expr, pwWordTextMax)
}

// maskSQLBound is maskSQL with the bound on a word-holding text given (pwWordTextMax in every read; another bound only
// in the measuring row, masklong_test.go).
func maskSQLBound(expr string, bound int) string {
	if maskFailForTest {
		return `regexp_replace((` + expr + `)::text, '(', '')`
	}
	e := `(CASE WHEN (` + expr + `) ~* ` + sqlLit(pwAnyWordRE) + ` THEN ` + maskWordsSQL(expr, bound) + ` ELSE (` + expr + `)::text END)`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwPairRE) + `, ` + sqlLit(`\1=<masked>`) + `, 'gi')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwURLRE) + `, ` + sqlLit(`\1<masked>@`) + `, 'gi')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwURLHostTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwURLTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwURLUserTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwTSQLRE) + `, ` + sqlLit(`\1\2\3\4\5<masked>`) + `, 'i')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwCmdLineRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwKeyBlockRE) + `, ` + sqlLit(`\1<masked>\2`) + `, 'g')`
	e = `regexp_replace(` + e + `, ` + sqlLit(pwKeyBlockOpenRE) + `, ` + sqlLit(`\1<masked>`) + `)`
	return e
}

// pwSepRE is what the server's lexer reads between the word and its value, as far as a pattern can follow it: white
// space, or none (scan.l, REL_13_STABLE L219 / L226 / L343-344 and REL_18_STABLE L208 / L215 / L331-332: a keyword ends
// where no identifier character follows, so a quote may follow it directly; 'space' is [ \t\n\r\f] at REL_13 and
// [ \t\n\r\f\v] at REL_18, the wider set taken). With nothing between, scan.l's ident_cont (letters, the bytes 0x80 to
// 0xFF, digits, '_' and '$': [A-Za-z\200-\377_0-9\$], REL_18 L332, REL_13 L344) makes the word and a dollar tag or a $n
// one identifier, and the word and the E or U of
// an E'...' or U&'...' literal one identifier before a separate literal (the server's 'unrecognized role option
// "passworde"'); the patterns mask each all the same, since a statement the server refuses is still kept by the log and
// a session's last statement. A comment there is no separator a pattern can follow (block comments nest: scan.l's
// xcdepth, REL_18 L456-466): pwCommentRE takes it.
const pwSepRE = `[ \t\n\r\f\v]*`

// pwQuotedNameRE is the option name "password" in double quotes, also as a U& identifier (the server's parser turns
// U&"password" into the identifier password: parser.c REL_18, UIDENT then IDENT), with the UESCAPE clause such an
// identifier may carry before the value. Its escape character is any string constant of one byte (parser.c REL_18
// L256-275, REL_13 L211-230, 'had better be SCONST'), and scan.l gives an SCONST for a plain, an E'...' and a
// dollar-quoted literal, each with its escapes and a plain or E'...' one continued on a later line (REL_18 L224-230,
// L261-266, L285-287, L548-551; REL_13 L235-241, L272-277, L296-298, L523-526). What this reads as the escape, by
// pwUescapeReadRE: a plain or an E'...' literal of one character other than a quote or a backslash, and a dollar quote
// of one character whose tag is any run pwDollarRE reads (a digit, a byte from 0x80 up; written with no two dollar signs
// side by side: a read may stand inside a dollar-quoted body). Any other spelling after UESCAPE - an escape sequence,
// a backslash (what it means turns on E and on standard_conforming_strings), the literal continued on a later line, a
// comment, no literal - is cut: the text is masked from UESCAPE to its end (pwUescapeRE, pwUescapeContRE; the cost: a
// backslash as the escape character loses the statement's rest). Only non-capturing groups: the patterns built on it
// keep their numbering.
const pwQuotedNameRE = `(?:U&"PASSWORD"(?:` + pwSepRE + `UESCAPE` + pwSepRE + pwUescapeLitRE + `)?|"PASSWORD")`

// pwUescapeLitRE is the escape literal the read takes after UESCAPE (pwQuotedNameRE).
const pwUescapeLitRE = `(?:E?'[^'\\]'|\$[^$ \t\n\r\f\v]*\$[^$]\$[^$ \t\n\r\f\v]*\$)`

// pwUescapeRE is U&"password" and its UESCAPE, then the separator: where what follows is not pwUescapeLitRE
// (pwUescapeReadRE), or is a plain or E'...' one continued on a later line (pwUescapeContRE: scan.l joins the pieces,
// so 'a', a line break and an empty literal are the escape 'a', the value after them), the text is masked from the
// name to its end.
const pwUescapeRE = `U&"PASSWORD"` + pwSepRE + `UESCAPE` + pwSepRE

// pwUescapeReadRE and pwUescapeContRE: see pwUescapeRE.
const (
	pwUescapeReadRE = pwUescapeRE + pwUescapeLitRE
	pwUescapeContRE = pwUescapeRE + `E?'[^'\\]'` + pwContinueRE + `'`
)

// pwWordRE is the word before a value: PASSWORD, the option name "password" in double quotes (a user mapping's or a
// server's OPTIONS; the patterns read every case, the server's folded and its kept one alike), or IDENTIFIED BY. The
// token read finds these words alone; libpq's other secrets named as such an option are pwOptionKeyRE's.
const pwWordRE = `(PASSWORD|` + pwQuotedNameRE + `|IDENTIFIED[ \t\n\r\f\v]+BY)`

// pwContinueRE is what scan.l reads between two pieces of one literal (its quotecontinue, whitespace_with_newline:
// REL_18 L224-230 and L585-592, REL_13 L235-241 and L560): blanks and line comments before a line break (a comment on
// the first piece's own line: non_newline_whitespace, REL_18 L225, horiz_whitespace at REL_13 L236), the line break,
// then any blanks, line breaks and line comments each ended by its line break - 'a' <newline> 'b' and 'a' -- c
// <newline> 'b' are each the one literal 'ab' (as PostgreSQL 13 and 18 read them). A block comment between them is no
// part of it: the server refuses 'a' /* c */ <newline> 'b'.
const pwContinueRE = `(?:[ \t\f\v]|--[^\n\r]*)*[\n\r](?:[ \t\n\r\f\v]|--[^\n\r]*[\n\r])*`

// pwPlainBody and pwEBody are what stands inside a piece of a plain (or U&) and of an E'...' literal: a doubled quote,
// and in an E'...' literal a backslash escape too.
const (
	pwPlainBody = `(?:[^']|'')*`
	pwEBody     = `(?:[^'\\]|''|\\(?:.|\n))*`
)

// pwLiteral is a literal opened by open with every piece the server joins to it (pwContinueRE), each piece's inside
// body; a text that ends inside the literal - its first piece or a later one, right after a backslash too (an E'...'
// literal's escape the cut split) - is taken to its end (the open tail: a statement the server or a read cut there).
func pwLiteral(open, body string) string {
	return open + body + `(?:'(?:` + pwContinueRE + `'` + body + `')*(?:` + pwContinueRE + `'` + body + `\\?$)?|\\?$)`
}

// pwQuotedRE is the word before a quoted, an E'...' or a U&'...' literal with every piece the server joins to it, or a
// text that ends inside one (pwLiteral), or a $n parameter.
var pwQuotedRE = `(` + pwWordRE + pwSepRE + `)(` + pwLiteral(`'`, pwPlainBody) + `|` + pwLiteral(`E'`, pwEBody) + `|` +
	pwLiteral(`U&'`, pwPlainBody) + `|\$[0-9]+)`

// pwCommentRE is the word (or IDENTIFIED alone, before its BY, or U&"password" UESCAPE before its escape literal), then
// a block or a line comment where its value would stand, then the rest of the text: neither the server's nor Go's regular expressions count nested comments, so the
// mask never looks for the comment's end.
const pwCommentRE = `((PASSWORD|` + pwQuotedNameRE + `|U&"PASSWORD"` + pwSepRE + `UESCAPE|IDENTIFIED[ \t\n\r\f\v]+BY|IDENTIFIED)` + pwSepRE + `)(/\*|--).*$`

// pwPairWordsRE is the names of a connection pair that hold a password or a secret's path: the pair the mask reads
// (pwPairRE) opens with it, and a role's or a database's entry under mask_settings on is masked whole when one of them
// stands before its '=' (roleEntryPassword).
//
// scram_client_key and scram_server_key are libpq's from PostgreSQL 18: the keys a role signs in with in place of its
// password. oauth_client_secret is its OAuth client's.
const pwPairWordsRE = `(` + pwPairNames + `)`

// pwPairNames is that list, for the patterns that read a pair to its blank alone.
const pwPairNames = `password|passfile|sslkey|sslpassword|pwd|scram_client_key|scram_server_key|oauth_client_secret`

// pwPairRE is a connection pair as libpq reads it (fe-connect.c's conninfo_parse, REL_18_STABLE L6285 on: the name
// ends at '=' or white space, blanks around '=' are skipped, a value in '...' takes a backslash as an escape and ends
// at an unescaped quote, a line break inside it too, a bare value takes a backslash as an escape and ends at white
// space): the name, '=', and the value - a quoted value whole, across line breaks; a value opened by two quotes (a quoted
// value inside a statement's literal, its quotes doubled) or by a backslash-escaped quote (inside an E'...' literal) is
// masked to the text's end, since the pattern cannot read where it ends and libpq reads it across a line break; a
// quoted value never closed is masked to the text's end, one the text ends inside right after a backslash too. An
// escaped character is written \\(?:.|\n) in a quoted and in a bare value alike (libpq copies the byte after a
// backslash, a line break too: fe-connect.c L6371-6376), which reads the same in the server's patterns (where '.' takes
// a line break) and in Go's.
//
// T-SQL's two quotings of PASSWORD = are read too, since a T-SQL statement reaches the store inside a PostgreSQL text
// (a statement the server refuses, which the log and a session's last statement keep; a pg_cron command; a literal): a
// value opened by a double quote (a literal under SET QUOTED_IDENTIFIER OFF) or by N and a quote (the form SSMS scripts
// a login in) is read to its close with the quote doubled inside, and masked to the text's end when it never closes;
// one opened by N and two quotes (that form inside a statement's literal, its quotes doubled) is masked to the text's
// end, as two quotes are. After such a value's close the bare value's characters still count (libpq has no double
// quote quoting: password="a"b is the one value "a"b to it), so each reading takes at least what the bare one takes.
// A bare value therefore never opens with a double quote.
//
// A value in single quotes is read with libpq's backslash and with T-SQL's doubled quote alike (pwQuotedBody: a T-SQL
// PASSWORD = value whose quote is doubled inside is one value to its closing quote), so the reading never ends before
// either one ends; one never closed is masked to the text's end. After its close the bare value's characters are
// taken too, as after N'...' and "...": the mark the reading writes is a bare value at a second pass, which would take
// a character glued to it (T-SQL's comma before the next option), so the stored text would change again; the cost,
// named in README: that character is masked with the value. A value joined to what follows by || (pwJoinedRE) -
// a quote that closes it, then || - goes on past that quote, so it is masked to the text's end: the statement
// literal's own closer right after '=' ('... password=' || 'secret'), the quote that ends a bare value inside a
// statement's literal ('... password=abc' || 'def'), or a quoted value then ||; the cost, named in README: a later
// part that holds no password is masked with it.
//
// A value joined in any other way - concat's or any function's next argument, T-SQL's +, format's %s - is masked to
// the text's end too, by readings that name no operator: a value that runs into a quote - empty, the quote right after
// '=', or a bare run of a value's characters - and whose quote is followed by anything but what a value whole inside
// its own literal keeps (pwToCloseRE, pwNotKeepSQL: the quote may have closed a statement's literal, and no copy can
// tell that from a quoted value's opening, so the reading fails closed - in a text cut before its quotes are even too);
// a quoted value whose close is followed by an odd number of quotes in the rest of the text, a comment's quotes left
// uncounted where that gives an odd number (pwOddQuotesRE: the quote right after '=' closed a statement's literal, so
// the rest stands inside the next one); a quoted value of signs alone with no letter or digit (pwSignsBody: the
// separator between two literals, ', ' or ' + ', read as a value); and a value opened by '%' (a format's placeholder;
// written \x25 so no format verb stands in a query's text). A value whole inside its own literal and followed by ';',
// the text's end, FROM, WHERE, AS and a name with no ')' closing after it, or ')' followed past blanks alone by one of
// those ('host=h password=x' AS c, myfn('host=h password=x') FROM t) keeps what follows the literal. The costs, named
// in README: a statement whose connection string ends in an empty value at a literal's close loses the rest of its
// text in storage, and so does one whose password is a quoted value of signs alone or opens with '%'; a quoted value
// outside any literal (libpq's password='a b' host=h, T-SQL's PASSWORD = 'x', CHECK_POLICY = OFF, its N'x' too)
// loses the text after it; a value whole inside its literal followed by any keyword not on that list (ASC, a cast's
// '::') loses the rest of the text; and so does one followed by an alias inside a parenthesis (a subquery's).
//
// The order holds the rule both copies need (Go picks the first alternative that matches, the server the longest):
// every alternative to the text's end comes first, and where two others match at one place the one listed first is
// the longer. The two copies differ in the keep list alone: Go's case folding reads the long s (U+017F) as an s and
// the Kelvin sign (U+212A) as a k, where the server does not, so Go's copy (pwPairREGo) reads the S of AS and the first
// character of AS's name without folding (pwNotKeepGo) - an identifier that only folds to AS is no AS in either copy,
// and a name that opens with one of those two is no name in either.
const (
	pwPairNameRE = pwPairWordsRE + pwSepRE + `=` + pwSepRE
	pwPairEndRE  = `''(?:.|\n)*$|\\'(?:.|\n)*$|N''(?:.|\n)*$|N'(?:[^']|'')*$|"(?:[^"]|"")*$|` +
		pwQuotedBody + `'` + pwJoinedRE + `|` + pwBareRun + `'` + pwJoinedRE + `|` + pwQuotedBody + `\\?$|` +
		pwQuotedBody + `'` + pwOddQuotesRE + `|` + pwSignsBody + `'(?:.|\n)*$|\x25(?:.|\n)*$|` + pwToCloseRE + `'` + pwSepRE
	pwPairStopRE = `(?:.|\n)*$|` +
		pwQuotedBody + `'` + pwBareRest + `|N'(?:[^']|'')*'` + pwBareRest + `|"(?:[^"]|"")*"` + pwBareRest +
		`|(?:[^ \t\n\r\f\v'"\\]|\\(?:.|\n))` + pwBareToQuote + `)`
	pwPairRE   = pwPairNameRE + `(` + pwPairEndRE + pwNotKeepSQL + pwPairStopRE
	pwPairREGo = pwPairNameRE + `(` + pwPairEndRE + pwNotKeepGo + pwPairStopRE
)

// pwToCloseRE is a pair value up to a quote: nothing (the quote right after '='), or a bare run - no white space and no
// quote, a backslash taking the character after it, its first character no double quote.
const pwToCloseRE = `(?:(?:[^ \t\n\r\f\v'"\\]|\\(?:.|\n))(?:[^ \t\n\r\f\v'\\]|\\(?:.|\n))*)?`

// pwNotKeepSQL is the first token after that quote (and its blanks) when it is none a value whole inside its own literal
// keeps - ';', the text's end, FROM, WHERE (each a whole word: followed by white space, a parenthesis, a comma, a
// semicolon, a quote or the text's end), AS and a name (pwNotKeepAS), or ')' followed past blanks alone by one of
// those (a second ')', a comma, an operator or a comment after it cuts) - since a keep token can stand between the
// literal's close and a join (lower('... password=ab') || 'cd', CAST('... password=ab' AS text) || 'cd', T-SQL's
// CONVERT(varchar(99), '...Password=ab') + 'cd'). A keyword the list does
// not name only masks more. pwNotKeepGo is the same in Go's copy, the S of AS and the first character of AS's name read
// without case folding.
//
// pwNotKeepAS is AS's rest when AS cuts: a word that only starts with AS (ASC), no name after it past blanks (a name
// opens with a letter, '_' or '"'), or a ')' that closes after it - AS inside an open parenthesis, a CAST's - read as a
// run of balanced parentheses two levels deep, then ')' (pwKeepParen; one nested deeper hides the ')' after it, and a
// parenthesis inside a later literal counts too, which only masks more). The cost, named in README: an alias inside a
// parenthesis (a subquery's) loses the rest of the text.
const (
	pwKeepCont    = `[^ \t\n\r\f\v(),;'"]`
	pwKeepParen   = `(?:[^()]|\((?:[^()]|\([^()]*\))*\))*\)`
	pwNotKeepFW   = `|F(?:$|[^R]|R(?:$|[^O]|O(?:$|[^M]|M` + pwKeepCont + `)))|W(?:$|[^H]|H(?:$|[^E]|E(?:$|[^R]|R(?:$|[^E]|E` + pwKeepCont + `))))`
	pwNotKeepAS   = `S(?:` + pwKeepCont + `|[ \t\n\r\f\v]*(?:$|[^A-Za-z_" \t\n\r\f\v])|` + pwKeepParen + `)`
	pwNotKeepASGo = `(?-i:[Ss])(?:` + pwKeepCont + `|[ \t\n\r\f\v]*(?:$|(?-i:[^A-Za-z_" \t\n\r\f\v]))|` + pwKeepParen + `)`
	pwNotKeepSQL  = `(?:[^AFW); \t\n\r\f\v]|A(?:$|[^S]|` + pwNotKeepAS + `)` + pwNotKeepFW +
		`|\)[ \t\n\r\f\v]*(?:[^AFW; \t\n\r\f\v]|A(?:$|[^S]|` + pwNotKeepAS + `)` + pwNotKeepFW + `))`
	pwNotKeepGo = `(?:[^AFW); \t\n\r\f\v]|A(?:$|(?-i:[^Ss])|` + pwNotKeepASGo + `)` + pwNotKeepFW +
		`|\)[ \t\n\r\f\v]*(?:[^AFW; \t\n\r\f\v]|A(?:$|(?-i:[^Ss])|` + pwNotKeepASGo + `)` + pwNotKeepFW + `))`
)

// pwOddQuotesRE is the rest of a text that holds an odd number of single quotes, to its end, where a line or a block
// comment's quotes may go uncounted (a lone quote in a comment - don't, it's - is no quote): read either way, so it
// matches wherever the plain count is odd and wherever leaving a comment out makes it odd.
const pwOddQuotesRE = `[^']*'(?:[^']|'[^']*'|--[^\n\r]*|/\*(?:[^*]|\*+[^*/])*\*+/|/\*(?:.|\n)*$)*$`

// pwSignsBody is a pair value's opening quote and a run with no letter, digit, quote or backslash. The letters s, k and
// i are left out of the letters (a value of them alone is read as signs in both copies): Go's (?i) would add the
// case-folding partners of s and k, the long s and the Kelvin sign, to the letters, where the server adds none, and the
// server's case-insensitive class under a Turkish or Azeri collation may add the dotted I and the dotless i as partners
// of i, where Go adds none - and an ASCII pattern cannot name any of them for the other copy.
const pwSignsBody = `'[^A-HJL-RT-Za-hjl-rt-z0-9'\\]*`

// pwQuotedBody is a pair value's opening quote and what stands inside it: anything but a quote or a backslash, a
// doubled quote (T-SQL's), or a backslash with the character after it (libpq's).
const pwQuotedBody = `'(?:[^'\\]|''|\\(?:.|\n))*`

// pwBareRun is a run of a value's characters with no white space, a backslash taking the character after it - a bare
// value up to a quote, or nothing.
const pwBareRun = `(?:[^ \t\n\r\f\v\\]|\\(?:.|\n))*`

// pwJoinedRE is what follows a quote that closes a pair value joined to the next part: the separator, ||, and the
// rest of the text.
const pwJoinedRE = pwSepRE + `\|\|(?:.|\n)*$`

// pwBareRest is what stands glued to a quoted pair value's close: anything but white space, a backslash taking the
// character after it.
const pwBareRest = `(?:[^ \t\n\r\f\v\\]|\\(?:.|\n))*`

// pwBareToQuote is what a bare pair value reads after its first character: as pwBareRest, up to a quote. A quote after
// it that the text goes on from is an earlier alternative's (the value cut to the text's end), so the quote met here
// closes the statement's literal around the pair, and it stays: taken with the value, every later quote of the text
// would be read the wrong way round by the mask that runs over this one's output (MaskCredentials).
const pwBareToQuote = `(?:[^ \t\n\r\f\v'\\]|\\(?:.|\n))*`

// pwTSQLRE is the T-SQL forms whose password stands where no word rule reads it, each cut from its word to the text's
// end (the word kept, then the mark): SECRET = (CREATE or ALTER CREDENTIAL, a database scoped credential), sp_addlogin
// and sp_password (their passwords are positional arguments, or named ones in either quote), sp_addlinkedsrvlogin,
// sp_addapprole and sp_setapprole (a positional password), sp_approlepassword (the word in its name would take the
// role's name as the value, the password after it kept), ENCRYPTBYPASSPHRASE and DECRYPTBYPASSPHRASE (the passphrase,
// their first argument), DECRYPTBYCERT (a certificate's password, its third argument: Microsoft's DECRYPTBYCERT page),
// PWDCOMPARE (the clear-text password it compares, its first argument: Microsoft's PWDCOMPARE page), the other
// functions and procedures whose Microsoft page shows a password argument (read from the cryptographic functions', the
// security functions' and the security procedures' list pages: DECRYPTBYASYMKEY, DECRYPTBYKEYAUTOASYMKEY,
// DECRYPTBYKEYAUTOCERT, SIGNBYASYMKEY, SIGNBYCERT, PWDENCRYPT, CERTPRIVATEKEY, sp_change_users_login,
// sp_control_dbmasterkey_password, sp_xp_cmdshell_proxy_account), OPENDATASOURCE (its connection string, whose value
// may hold a blank the pair rule stops at),
// and OPENROWSET with a ';' inside its parenthesis - before the first ')' outside a quote, or inside a quoted string
// before it (the positional 'datasource' ; 'user_id' ; 'password' form, and a provider string with its pairs), so an
// OPENROWSET(BULK ...) keeps its text whatever follows it. A SQL Server client tool's command line is a rule of its own
// after this one (pwCmdLineRE): it keeps the text before its switch, where one of these forms may stand. No boundary is read around a word and no quote is read after
// it, so the cut takes more than the value: a name that ends in secret before '=' and a name that holds one of the other
// words lose the text's rest. A text that holds none of the words
// is not touched. Each word is one the password pass picks (pwPickWords). The calls that take a key or a password
// (pwKeyCallRE) are its fourth form, cut the same way, the boundary before the name kept with it; DECRYPTBYCERT and the
// other certificate and key calls stand in both, so they are cut with no literal in them too. Its fifth form is no
// T-SQL: libpq's other secrets named as an option (pwOptionKeyRE), here so the mask compiles no pattern more.
const pwTSQLRE = `(?:(SECRET)` + pwSepRE + `=|(sp_addlogin|sp_password|sp_addlinkedsrvlogin|sp_addapprole|sp_setapprole|` +
	`sp_approlepassword|ENCRYPTBYPASSPHRASE|DECRYPTBYPASSPHRASE|DECRYPTBYCERT|PWDCOMPARE|DECRYPTBYASYMKEY|DECRYPTBYKEYAUTOASYMKEY|` +
	`DECRYPTBYKEYAUTOCERT|SIGNBYASYMKEY|SIGNBYCERT|PWDENCRYPT|CERTPRIVATEKEY|sp_change_users_login|sp_control_dbmasterkey_password|` +
	`sp_xp_cmdshell_proxy_account|OPENDATASOURCE)|(OPENROWSET)` + pwSepRE + `\((?:[^;)']|'[^';]*')*(?:'[^']*)?;|` +
	pwKeyCallRE + `|` + pwOptionKeyRE + `)(?:.|\n)*$`

// pwOptionKeyRE is one of libpq's secrets other than a password named as an option, with no '=': a user mapping's or a
// server's OPTIONS (scram_client_key '...'), which postgres_fdw and dblink_fdw take from PostgreSQL 18. The name, the
// double quote that closes it where it is quoted (escaped or doubled where the statement stands inside another text),
// then what opens a value - a quote with or without its E, U& or N, a dollar quote, a comment, the UESCAPE of a U&
// name - and the text is cut from there to its end. The cost: a text that names one of the three right before a quote
// (keyword = 'scram_client_key') loses its rest. A pair's value is masked before this (pwPairRE), and its mark opens no
// value, so a pair keeps the text after it.
const pwOptionKeyRE = `((?:scram_client_key|scram_server_key|oauth_client_secret)(?:\\?")*)` + pwSepRE +
	`(?:(?:E|U&|N)?\\?'|\$|/\*|--|UESCAPE)`

// pwCmdLineRE is a password on a SQL Server client tool's command line: sqlcmd, bcp or osql (each takes its password
// as -P; osql's /P too), then the text up to its first switch - a '-' or a '/' and a P, after a blank or a quote - kept
// with the switch, the rest of the text cut. It runs after pwTSQLRE, never as one of its alternatives: the kept text
// may hold a key-taking call or a T-SQL form, and the leftmost match would keep that one's value. The kept part is read unit by unit, each a run of
// blanks and quotes and the word after it, and no unit is a word that starts with the switch, so the kept part cannot
// run past the first switch: the Go copy (leftmost-first) and the server's (leftmost-longest) end it at the same place,
// whatever a later switch. Case is not read, so sqlcmd's own -p (its statistics) is read as -P, a named cost; no
// boundary is read around the tool's name, so a name that holds one (nosql) loses the text after a later -p or -P.
// psql's -P (its --pset) names none of the three and is kept.
const (
	pwCmdSep    = `[ \t\n\r\f\v'"]`
	pwCmdWord   = `[^ \t\n\r\f\v'"]`
	pwCmdLineRE = `((?:sqlcmd|bcp|osql)` + pwCmdWord + `*(?:` + pwCmdSep + `+(?:[^-/ \t\n\r\f\v'"]` + pwCmdWord + `*|[-/](?:[^P \t\n\r\f\v'"]` +
		pwCmdWord + `*)?))*` + pwCmdSep + `+[-/]P)(?:.|\n)*$`
)

// pwKeyCallNames are the calls that take a key or a password as an argument: pgcrypto's pgp_sym_encrypt and
// pgp_sym_decrypt and their _bytea forms (the password), pgp_pub_decrypt and its _bytea form (the secret key and its
// password), encrypt, decrypt, encrypt_iv, decrypt_iv and hmac (the key), crypt (the password); and T-SQL's
// DECRYPTBYCERT, DECRYPTBYASYMKEY, DECRYPTBYKEYAUTOCERT, DECRYPTBYKEYAUTOASYMKEY, SIGNBYCERT and SIGNBYASYMKEY (the
// certificate's or the key's password; ENCRYPTBYPASSPHRASE and DECRYPTBYPASSPHRASE are pwTSQLRE's own words). Not in
// the list: pgp_pub_encrypt (it takes a public key), pgp_key_id, armor and dearmor (no secret: an armored private key's
// own text is pwKeyBlockRE's), digest, gen_salt and gen_random_bytes (no key). A name is followed by its call's '('
// alone, so no two names match at one place and their order changes nothing.
const pwKeyCallNames = `pgp_sym_encrypt_bytea|pgp_sym_encrypt|pgp_sym_decrypt_bytea|pgp_sym_decrypt|pgp_pub_decrypt_bytea|` +
	`pgp_pub_decrypt|encrypt_iv|decrypt_iv|encrypt|decrypt|hmac|crypt|DECRYPTBYCERT|DECRYPTBYASYMKEY|DECRYPTBYKEYAUTOCERT|` +
	`DECRYPTBYKEYAUTOASYMKEY|SIGNBYCERT|SIGNBYASYMKEY`

// pwKeyCallRE is a key-taking call (pwKeyCallNames) whose arguments may hold a literal key: its name - after the text's
// start or a character that is no letter, digit, '_' or '$' (a '.' of a schema, a blank, '(' or ','), kept with the
// name in the capture since the server's patterns have no \b, then the name's closing double quote if it is quoted -
// then white space and its '(', then the call's arguments up to the first character that is none of a plain argument's
// (anything but '(', ')', a quote, '$', '/' or '-'; a $n parameter): a quote (a literal, E'...', N'...', a quoted
// identifier), a dollar quote, a '(' (a nested call or parenthesis, which a pattern cannot match to its close), or a
// '/' or a '-' (a comment, which may hold a ')'); a comment between the name and its '(' counts as well. A call whose
// arguments reach their first ')' with none of them - pgp_sym_decrypt(payload, $1), a key from a column - is no match
// and keeps its text. The letters s and k are left out of the boundary's letters, as pwSignsBody leaves them out of
// its letters (Go's (?i) would add the long s and the Kelvin sign to them, the server adds none), so a name right
// after an s or a k is read as a call too. The costs, named in README: the statement's text after the call is not kept,
// and every literal inside the call cuts it - the key, the data, a cipher's name (hmac(payload, $1, 'sha256')) - and
// so does a nested call, a comment, a '-' or a '/' inside it, a literal or not. A '$' that is no $n is written
// \$(?:[^0-9]|$), never with the end anchor right after the escaped sign: the mask's SQL holds no two dollar signs side
// by side, since a read may stand inside a dollar-quoted body (TestMaskSQLFitsItsReads). A whole C-style escape of an
// E'...' literal also stands before the name as a blank would (pwEscapeRE), and so does an escape of a U&'...' literal
// (pwUnicodeEscapeRE): the last character of each is a letter or a digit, which the boundary's class alone refuses.
const pwKeyCallRE = `((?:^|[^A-JL-RT-Za-jl-rt-z0-9_$]|` + pwEscapeRE + `|` + pwUnicodeEscapeRE + `)(?:` + pwKeyCallNames + `)"?)` + pwSepRE +
	`(?:\((?:[^()'"$/-]|\$[0-9])*(?:[('"/-]|\$(?:[^0-9]|$))|/\*|--)`

// pwEscapeRE is one whole C-style escape of an E'...' literal as PostgreSQL 18's String Constants with C-Style Escapes
// lists them (its Table 4.1): \b \f \n \r \t, an octal byte \o to \ooo, a hexadecimal byte \xh or \xhh, and the
// Unicode \uxxxx and \Uxxxxxxxx - each read to its last digit, so a name after '\012', '\x0a' or a Unicode escape is
// read as after any other escape. No letter s or k stands in it, so the two copies' case folding reads it alike.
const pwEscapeRE = `\\(?:[bfnrt]|[0-7]{1,3}|x[0-9A-Fa-f]{1,2}|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8})`

// pwUnicodeEscapeRE is one escape of a U&'...' literal as PostgreSQL 18's String Constants with Unicode Escapes reads
// it: the escape character, then four hexadecimal digits, or a '+' and six. The escape character is a backslash, or the
// one a UESCAPE clause names - and that clause stands after the literal's close, where a rule read before the name
// cannot see it. So the rule takes any character such a clause may name (any but a hexadecimal digit, '+', a quote, a
// double quote or white space, as that page says), a backslash among them: the safe side. Its cost, named in README: a
// name whose five characters before a key-taking call's name are such a character and four hexadecimal digits
// (app_cafehmac(x, 'v')) is cut as a call. No letter s or k stands in it, so the two copies' case folding reads it alike.
const pwUnicodeEscapeRE = `[^0-9A-Fa-f+'" \t\n\r\f\v](?:[0-9A-Fa-f]{4}|\+[0-9A-Fa-f]{6})`

// pwKeyBlockHead is a private key block's BEGIN line up to its closing dashes: a PEM block's (PRIVATE KEY, RSA, EC,
// ENCRYPTED, OPENSSH ... PRIVATE KEY) and an OpenPGP armored private key's (PGP PRIVATE KEY BLOCK). Read in upper case
// alone, as the blocks are written, by both copies (no 'i' flag on the server, no (?i) in Go), so no case folding
// differs between them.
const pwKeyBlockHead = `-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?`

// pwKeyBlockRE is a private key block: its BEGIN line (capture 1 holds it without its closing dashes), a body with no
// '--' in it (an encrypted block's Proc-Type and DEK-Info lines and a PGP block's checksum hold single dashes; the body
// reads ([^-]|-[^-])*, so no lazy quantifier is needed - the server's engine takes one pattern's greediness from its
// first quantifier), then its END line (capture 2), or the text's end (a text cut inside the block). Each match ends at
// one place, the first '--' or the text's end, so the server's longest match and Go's first are the same one. The body
// masks, the two lines kept around the mark (\1<masked>\2), every match ('g'): as the T-SQL forms keep their word, the
// kept BEGIN line keeps the pick's 'private key' in the masked text, which the stored rewrite reads a pg_cron run's
// message by (TestPasswordPickReadsTheMasksOutput). It is kept WITHOUT its closing dashes, so it is no BEGIN line any
// more: pwKeyBlockOpenRE after it, and a second pass, read none there (kept whole, the open-block rule took every masked
// block's END line and the text after it). pwKeyBlockOpenRE is a BEGIN line pwKeyBlockRE
// left - its body met a '--' that does not open its END line - kept the same way, then the mark for the rest of the
// text.
const (
	pwKeyBlockRE     = `(` + pwKeyBlockHead + `)-----(?:[^-]|-[^-])*(?:(-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----)|-?$)`
	pwKeyBlockOpenRE = `(` + pwKeyBlockHead + `)-----(?:.|\n)*$`
)

// pwBareRE is the bare-word form: PASSWORD (or the option name "password") and white space, then anything but a quote,
// a $n parameter, NULL or the text's end, and the rest of the text.
const pwBareRE = `((` + pwQuotedNameRE + `|PASSWORD)[ \t\n\r\f\v]+)(?![ \t\n\r\f\v']|\$[0-9]|NULL([ \t\n\r\f\v;),]|$)|$).*$`

// pwDollarRE is the word before a dollar quote's opening tag, then the rest of the text; the same pattern in the
// server's regular expressions and in Go's (with (?is) there).
const pwDollarRE = `(` + pwWordRE + pwSepRE + `)\$[^$ \t\n\r\f\v]*\$.*$`

// pwEStringRE is the word before an E'...' literal that holds a backslash before its close (a backslash-escaped quote
// does not close it), then the rest of the text.
const pwEStringRE = `(` + pwWordRE + pwSepRE + `)E'(?:[^'\\]|'')*\\.*$`

// pwURLRE is a URL's user and its ':', of any scheme, then everything to the last '@' of the line. A text that only
// looks like a URL ('host:port', then another '@' on its line) loses the text between them.
const pwURLRE = `([a-z][a-z0-9+.-]*://[^:/@ \t\n\r\f\v]*:)[^\r\n]*@`

// pwURLTailRE and pwURLUserTailRE are the open tail of a URL: a text that ends inside a URL's password - its user and
// ':' and then no '@', no lone quote and no white space to the text's end (a URL ends at white space, so a URL with more
// text after it is no tail and is kept; a statement literal's doubled quote is part of it; a statement the
// server cut at track_activity_query_size, or the statements read's 16,384 characters) - masked from that ':' to the
// end, and one that ends inside its user part masked from the '//' to the end. pwURLHostTailRE is a cut
// password that held an '@': after pwURLRE's mark up to its last '@', what follows with no '/', blank or quote to the
// text's end is masked too. The costs, named: a text that ends in a URL with no '@' (a host and a port, say) loses it,
// and one that ends in a URL with a password at its host (a port or a query string after it, no '/', blank or quote)
// loses the host.
const (
	pwURLTailRE     = `([a-z][a-z0-9+.-]*://[^:/@ \t\n\r\f\v']*:)(?:[^@' \t\n\r\f\v]|'')*$`
	pwURLUserTailRE = `([a-z][a-z0-9+.-]*://)[^:/@ \t\n\r\f\v']+$`
	pwURLHostTailRE = `(:<masked>@)[^/ \t\n\r\f\v']*$`
)

// pwRoleHeadWords are the two words a text must hold for the bare-word form: a verb, then a role noun, each a whole
// word (no letter, digit or '_' beside it).
const (
	pwVerbWord = `(^|[^A-Za-z0-9_])(create|alter)([^A-Za-z0-9_]|$)`
	pwRoleWord = `(^|[^A-Za-z0-9_])(role|user|group)([^A-Za-z0-9_]|$)`
)

// pwRoleHeadSQL is the bare-word form's head on expr, in SQL, read on the text as it came (a word inside a literal
// counts too: that only masks more).
func pwRoleHeadSQL(expr string) string {
	return `(` + expr + ` ~* '` + pwVerbWord + `' AND ` + expr + ` ~* '` + pwRoleWord + `')`
}
