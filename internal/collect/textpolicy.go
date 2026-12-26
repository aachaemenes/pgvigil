package collect

import (
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/sqllex"
	"hash/fnv"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Query-text policy (config query_text: full | normalized | none). Statement text is the one thing a
// monitor stores that can carry data: a literal in a WHERE clause, a value in an INSERT. "full" keeps
// the text as the server shows it, credentials masked (MaskCredentials, under every mode); "normalized" replaces
// every literal with ? and drops comments before the text leaves the collector, and keys the text by a
// hash of that normalized form (one row per statement shape, nothing of the raw text kept); "none"
// stores no statement text and no text hash at all, only the counters. The policy runs in RunOnce on
// every row, after the collector and before the import, so each collector stays unaware of it.

// textPolicyKeys are the row columns that hold statement text: activity and statements rows carry
// query; log rows carry statement and detail (a deadlock's detail quotes the other process's statement).
var textPolicyKeys = []string{"query", "statement", "detail"}

// credentialKeys are the row columns the credential mask runs over under every mode: the statement text keys, the
// slow capture's statement shape, a message (a log line or a read's error can quote a connection string), the
// Extended Events reports (a deadlock's graph and a blocked process report hold each process's input buffer) and a
// plan (its text, and every string of its JSON form). A new text path puts its text under one of these keys (task 415).
var credentialKeys = []string{"query", "statement", "detail", "shape", "message", "graph", "report", "plan_text", "plan", "parameters"}

// The credential mask (task 415). Every form below is replaced by <masked> in the text of every row, under every
// text policy, on both engines, before the row leaves the collector:
//   - a private key block: -----BEGIN ... PRIVATE KEY----- (PGP, PEM, RSA, EC ...) to its END line, or to the end of a
//     text the server or a text cap cut before it;
//   - every string literal of a call of a function that takes a key, a passphrase or a password: pgcrypto's pgp_sym_*,
//     pgp_pub_decrypt*, encrypt*, decrypt*, hmac and crypt; SQL Server's ENCRYPTBYPASSPHRASE, DECRYPTBYPASSPHRASE,
//     DECRYPTBYCERT, DECRYPTBYASYMKEY, DECRYPTBYKEYAUTOCERT, DECRYPTBYKEYAUTOASYMKEY, SIGNBYCERT, SIGNBYASYMKEY,
//     CERTPRIVATEKEY, PWDCOMPARE, PWDENCRYPT;
//     and every literal, in single or in double quotes, of a positional EXEC of sp_addlogin, sp_password,
//     sp_addlinkedsrvlogin, sp_addapprole, sp_approlepassword, sp_setapprole up to the statement's end, and from the
//     password's own argument on of sp_change_users_login, sp_control_dbmasterkey_password and
//     sp_xp_cmdshell_proxy_account (a call by name is the keyword rule's; sp_password's @old and @new are masked here);
//   - the password of OPENROWSET('provider', 'datasource'; 'user'; 'password', ...);
//   - the value after PASSWORD =, SECRET =, KEY_SOURCE =, IDENTITY_VALUE =, IDENTIFIED BY, a password-named T-SQL
//     parameter (@rmtpassword = N'...') and PostgreSQL's PASSWORD '...' after ROLE / USER / GROUP / WITH /
//     ENCRYPTED / UNENCRYPTED, when it is a literal or a 0x value (a comment, or ODBC's { encrypt, may stand before it);
//   - key = value, key: value or key => value where the key holds password, passwd, pwd, secret, passfile, sslkey, or one of
//     libpq's scram_client_key and scram_server_key
//     (a connection string, libpq's keywords, SQLCMDPASSWORD with or without spaces, a named argument p_password =>);
//     in a string of name=value pairs parted by ';' the value runs to the next ';', blanks included, and into the
//     literals joined to it by +, || or CONCAT (semicolonValue, joinedPieces);
//   - the password of a URI's user:password@;
//   - a command line's -P inside a sqlcmd, bcp, osql or isql command, /P inside a sqlcmd, osql or isql one (the value
//     bare, quoted or in T-SQL's doubled quotes), -Password, -pw and -pwd; ConvertTo-SecureString's string; net use's password; dtexec's /DE and /Decrypt.
//
// An XML document (a SQL Server showplan, an Extended Events deadlock graph or blocked process report) is masked by
// MaskXML, value by value, so it stays XML; it also masks a plan's compiled and runtime value of a password-named @
// parameter. A cell that is a processing instruction (a community procedure's <?query ... ?> or <?query_plan ... ?>)
// is taken for a document too, and MaskXML masks the instruction's text.
//
// Inside a literal (dynamic SQL, an xp_cmdshell command, a connection string) a value in T-SQL's doubled quotes
// (two single quotes on each side of it) is one value, and the quote that closes the enclosing literal never starts one: the mask knows the text's
// literals before it looks for a value. It is a text rule: a password stored as an ordinary column value stays under
// full and is gone under normalized and none. Idempotent: a second pass changes nothing.
var (
	maskKeyBlockRE = regexp.MustCompile(`(?s)-----BEGIN (?:PGP PRIVATE KEY BLOCK|[A-Z0-9 ]*PRIVATE KEY)-----.*?(?:-----END (?:PGP PRIVATE KEY BLOCK|[A-Z0-9 ]*PRIVATE KEY)-----|\z)`)
	maskFuncRE     = regexp.MustCompile(`(?i)\b(?:pgp_sym_encrypt(?:_bytea)?|pgp_sym_decrypt(?:_bytea)?|pgp_pub_decrypt(?:_bytea)?|encrypt(?:_iv)?|decrypt(?:_iv)?|hmac|crypt|encryptbypassphrase|decryptbypassphrase|decryptbycert|decryptbyasymkey|decryptbykeyautocert|decryptbykeyautoasymkey|signbycert|signbyasymkey|certprivatekey|pwdcompare|pwdencrypt)\s*\(`)
	maskKeywordRE  = regexp.MustCompile(`(?i)(?:\bPASSWORD\b\s*(=\s*)?|\bSECRET\s*=\s*|\bKEY_SOURCE\s*=\s*|\bIDENTITY_VALUE\s*=\s*|\bIDENTIFIED\s+BY\s+|@\w*(?:password|passwd|pwd|secret)\w*\s*=\s*)`)
	maskRoleCtxRE  = regexp.MustCompile(`(?i)\b(?:ROLE|USER|GROUP|WITH|ENCRYPTED|UNENCRYPTED)\s+(?:(?:"[^"]*"|[^\s'"]+)\s+)?$`)
	maskPairRE     = regexp.MustCompile(`(?i)\b\w*(?:password|passwd|pwd|secret|passfile|sslkey|scram_client_key|scram_server_key)\w*\s*(=>|=|:)\s*`)
	maskURIRE2     = regexp.MustCompile(`(://[^:/@\s'"]+:)([^@\s/'"]+)(@)`)
	maskArgRE2     = regexp.MustCompile(`(?:^|[\s'"])((?i:-Password|-pwd|-pw)\b|[-/]P)\s*`)
	maskCmdRE      = regexp.MustCompile(`(?i)\b(?:sqlcmd|bcp|osql|isql)\b`)
	maskCmdSlashRE = regexp.MustCompile(`(?i)\b(?:sqlcmd|osql|isql)\b`)
	maskSecureRE2  = regexp.MustCompile(`(?i)(ConvertTo-SecureString\s+(?:-String\s+)?)("[^"]*"|'[^']*'|\S+)`)
	maskNetUseRE2  = regexp.MustCompile(`(?i)(\bnet\s+use\s+\S+\s+)([^/\s]\S*)`)
	maskDtsRE2     = regexp.MustCompile(`(?i)(/(?:DE|Decrypt)\s+)("[^"]*"|\S+)`)
	maskPlanParmRE = regexp.MustCompile(`(?is)<ColumnReference\b[^>]*\bColumn="@\w*(?:password|passwd|pwd|secret)\w*"[^>]*>`)
	maskPlanValRE  = regexp.MustCompile(`(Parameter(?:Compiled|Runtime)Value=")[^"]*(")`)
)

const masked = "<masked>"

// maskNoValueRE is what stands for a value and is none: a normalized literal, a parameter.
var maskNoValueRE = regexp.MustCompile(`^(?:\?|\$[0-9]+)$`)

// maskKeyBlocks is s with every private key block replaced by <masked>.
func maskKeyBlocks(s string) string { return maskKeyBlockRE.ReplaceAllString(s, masked) }

// MaskCredentials is s with every credential in the forms above replaced by <masked>.
func MaskCredentials(s string) string {
	if s == "" {
		return s
	}
	s = maskKeyBlocks(s)
	s = maskCalls(s)
	s = maskKeywordValues(s)
	s = maskPairs(s)
	s = maskURIRE2.ReplaceAllString(s, "${1}"+masked+"${3}")
	s = maskArgs(s)
	s = maskSecureRE2.ReplaceAllString(s, "${1}"+masked)
	s = maskNetUseRE2.ReplaceAllString(s, "${1}"+masked)
	return maskDtsRE2.ReplaceAllString(s, "${1}"+masked)
}

// MaskXML is the credential mask of an XML document: a SQL Server showplan, an Extended Events deadlock graph or a
// blocked process report. MaskCredentials over the document's text would write a raw <masked> into an attribute value
// or a text node, and the stored document would no longer be XML (the Plan cache's .sqlplan, the deadlock graph and the
// blocked process report pages parse it). Each attribute value and each text node is decoded, masked as MaskCredentials
// masks a text, and written back escaped only when the mask changed it (<masked> as &lt;masked&gt;), so the document
// stays XML and every value the mask leaves alone keeps its bytes. A showplan's ColumnReference of a password-named @
// parameter has its compiled and runtime values masked, and a statement whose text holds a credential word (password,
// passwd, pwd, secret: a parameter's or a column's name) - or is cut at the showplan's length, or has none (a live
// plan), and lists no parameter -
// has its expressions' literals and its auto-parameters' values masked too (OPTION (RECOMPILE) compiles a value in as a
// constant, simple parameterization lists a literal as @1; maskPlanCredStatements, run first, over the text as it came in).
//
// A CDATA section, a comment and a processing instruction hold raw text and are masked as they stand (<masked> inside
// one keeps the document XML). An instruction can be a whole cell: sp_WhoIsActive's formatted output writes a
// session's sql_text and sql_command as <?query -- ... --?> (its non-formatted output has no wrapper) and the
// DarlingData procedures write a statement as <?query ... ?> - a statement like any other. Such a cell is SQL
// Server's own writing and not always XML: a "?>" inside the statement is written as it is, so where an instruction
// ends is piEnd's rule, with its limits. A showplan an instruction wraps (sp_WhoIsActive's <?query_plan ... ?>) is
// masked as a document from <ShowPlanXML on (maskRaw), one level deep.
//
// A document the text ends inside is no longer XML: cut inside a tag, the rest is decoded and masked as a text; cut
// inside a comment, a CDATA section or an instruction, the rest is raw and masked as it stands. Idempotent, as
// MaskCredentials is.
func MaskXML(s string) string { return maskXML(s, false) }

// maskXML is MaskXML; inPlan: s is a showplan an instruction wraps, where a wrapper is not followed again.
func maskXML(s string, inPlan bool) string {
	if s == "" {
		return s
	}
	s = maskPlanCredStatements(s)
	var b strings.Builder
	b.Grow(len(s))
	// opens: where an instruction that opens the text begins (only white space before it); noEnd: a scan found no
	// "?>" that markup or the text's end follows, and none stands further on either (piEnd)
	opens, noEnd := len(s)-len(strings.TrimLeft(s, " \t\r\n")), false
	for i := 0; i < len(s); {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			b.WriteString(maskXMLText(s[i:]))
			break
		}
		b.WriteString(maskXMLText(s[i : i+lt]))
		i += lt
		rest := s[i:]
		// open: the section's opening when rest begins a comment, a CDATA section or an instruction (raw text)
		open, closing := "", ""
		switch {
		case strings.HasPrefix(rest, "<!--"):
			open, closing = "<!--", "-->"
		case strings.HasPrefix(rest, "<![CDATA["):
			open, closing = "<![CDATA[", "]]>"
		case strings.HasPrefix(rest, "<?"):
			open, closing = "<?", "?>"
		}
		end := -1
		switch {
		case open == "<?":
			end = piEnd(rest, i == opens, &noEnd)
		case open != "":
			if e := strings.Index(rest[len(open):], closing); e >= 0 {
				end = len(open) + e + len(closing)
			}
		default:
			end = xmlTagEnd(rest)
		}
		if end < 0 {
			if open != "" {
				b.WriteString(open + maskRaw(open, rest[len(open):], inPlan))
			} else {
				b.WriteString(maskXMLCut(rest))
			}
			break
		}
		if open != "" {
			b.WriteString(open + maskRaw(open, rest[len(open):end-len(closing)], inPlan) + closing)
		} else {
			b.WriteString(maskXMLTag(rest[:end]))
		}
		i += end
	}
	return b.String()
}

// piEnd is the length of the processing instruction s begins with (s starts "<?"); -1 when s holds no end of it.
// XML ends an instruction at its first "?>", but SQL Server writes a "?>" inside an instruction's text as it is (a
// statement that holds one, in a community procedure's <?query ... ?> cell: a password with those two characters, an
// XML document in a literal), and ending there leaves the rest of the statement behind - the tail of a value, or a
// statement whose quotes are then read inside out, its credentials kept. So:
//
//   - The cell is the instruction. One that opens the text (opens) and is not the XML declaration ends at the text's
//     last "?>" when only white space follows that one: the whole statement is masked as one text, and a second pass
//     finds the same end. Where the text does not end so, it ends at the first "?>" that markup follows (a document
//     that opens with an instruction), and where there is none the text ends inside it (-1: a cell cut at the
//     collector's cap is the statement still).
//   - Any other instruction (the declaration; one inside a document) ends at the first "?>" that white space and
//     then "<" or the text's end follows, as markup follows an instruction in the documents stored here; where no
//     "?>" is followed so, at the first one.
//
// noEnd is the caller's, one for a text: once a scan has found no "?>" followed so, none stands further on either,
// and a later instruction is not scanned again (a text of many such instructions is read once).
//
// The limits that remain: a cell INSIDE a document whose statement holds a "?>" that "<" follows (an XML declaration
// in a literal) still ends there, and what follows is masked as tags and text, its quotes read inside out - a
// credential there can stay; a cell cut after such a "?>" the same; a document with text right after an instruction
// (mixed content) ends it at a later "?>" that markup follows, and what stands between is masked raw; a document
// that opens with an instruction other than the declaration and ends with one is taken for one cell. None of the
// stored kinds (a showplan, a deadlock graph, a blocked process report) has one of these shapes, and no further end
// rule is added for a shape nothing stores: code that comes to store a document with a statement's instruction
// inside it owes the narrower end for that shape first (sp_WhoIsActive's own: a line end and then "--?>"). The docs
// say the four (security.html, 'Known limits of that mask').
func piEnd(s string, opens bool, noEnd *bool) int {
	first := strings.Index(s[2:], "?>")
	if first < 0 {
		return -1
	}
	first += 4
	cell := opens && !xmlDeclaration(s)
	if cell {
		if t := strings.TrimRight(s, " \t\r\n"); strings.HasSuffix(t, "?>") {
			return len(t)
		}
	}
	if !*noEnd {
		for end := first; ; {
			if t := strings.TrimLeft(s[end:], " \t\r\n"); t == "" || t[0] == '<' {
				return end
			}
			e := strings.Index(s[end:], "?>")
			if e < 0 {
				break
			}
			end += e + 2
		}
		*noEnd = true
	}
	if cell {
		return -1
	}
	return first
}

// xmlDeclaration: s begins with the XML declaration (<?xml and then white space or its end), not with an instruction
// whose target merely starts so.
func xmlDeclaration(s string) bool {
	return len(s) > 5 && s[:5] == "<?xml" && strings.IndexByte(" \t\r\n?", s[5]) >= 0
}

// maskRaw masks the raw text of a comment, a CDATA section or a processing instruction (body is what stands after
// open): MaskCredentials over it as it stands, nothing decoded. A showplan an instruction wraps - sp_WhoIsActive
// writes a plan that cannot be an xml value as <?query_plan ... ?>, to be saved as a .sqlplan file - is masked as
// the document it is from "<ShowPlanXML" on: a password-named parameter's values are masked (the text mask has no
// rule for them), and a masked value is written escaped, so the plan taken out of the wrapper stays XML. One level:
// inside such a plan (inPlan) an instruction is raw text and no more, so a text of wrappers inside wrappers costs
// one pass and no depth.
func maskRaw(open, body string, inPlan bool) string {
	if open == "<?" && !inPlan {
		if k := strings.Index(body, "<ShowPlanXML"); k >= 0 {
			return MaskCredentials(body[:k]) + maskXML(body[k:], true)
		}
	}
	return MaskCredentials(body)
}

// xmlTagEnd is the length of the tag s begins with (s[0] is '<'), its quoted values skipped; -1 when s ends inside it.
func xmlTagEnd(s string) int {
	var q byte
	for j := 1; j < len(s); j++ {
		switch c := s[j]; {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '>':
			return j + 1
		}
	}
	return -1
}

// xmlAttrRE is one attribute and its value, in double or in single quotes.
var xmlAttrRE = regexp.MustCompile(`(\s[A-Za-z_][\w.:-]*\s*=\s*")([^"]*)(")|(\s[A-Za-z_][\w.:-]*\s*=\s*')([^']*)(')`)

// maskXMLTag masks each attribute value of one tag, then a password-named plan parameter's values.
func maskXMLTag(tag string) string {
	tag = xmlAttrRE.ReplaceAllStringFunc(tag, func(m string) string {
		g := xmlAttrRE.FindStringSubmatch(m)
		head, val, q := g[1], g[2], g[3]
		if head == "" {
			head, val, q = g[4], g[5], g[6]
		}
		if val == "" {
			return m
		}
		dec := html.UnescapeString(val)
		if mv := MaskCredentials(dec); mv != dec {
			return head + xmlAttrEscape(mv) + q
		}
		return m
	})
	if maskPlanParmRE.MatchString(tag) {
		tag = maskPlanValRE.ReplaceAllString(tag, "${1}"+xmlAttrEscape("'"+masked+"'")+"${2}")
	}
	return tag
}

// maskXMLText masks one text node: decoded, masked, escaped again when the mask changed it.
func maskXMLText(t string) string {
	if strings.TrimSpace(t) == "" {
		return t
	}
	dec := html.UnescapeString(t)
	if mv := MaskCredentials(dec); mv != dec {
		return xmlTextEscape(mv)
	}
	return t
}

// maskXMLCut masks the rest of a document cut inside a tag: decoded first, so a literal SQL Server wrote as &apos;
// is one, and written raw (the document is no longer XML).
func maskXMLCut(t string) string {
	dec := html.UnescapeString(t)
	if mv := MaskCredentials(dec); mv != dec {
		return mv
	}
	return t
}

// xmlAttrEscape writes a value for an attribute: the five entities and the line ends as SQL Server writes them.
func xmlAttrEscape(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		case '\r':
			b.WriteString("&#xD;")
		case '\n':
			b.WriteString("&#xA;")
		case '\t':
			b.WriteString("&#x9;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// xmlTextEscape writes a text node's value: &, < and >.
func xmlTextEscape(v string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(v)
}

// looksXML: s begins (after white space) with a tag, a declaration, a processing instruction or a comment. A statement
// or a message of either engine does not - but a cell a community procedure writes as an instruction (<?query ... ?>)
// does, and MaskXML masks its text as the statement it is. PostgreSQL's placeholders (<IDLE>, <insufficient
// privilege>) read as one tag with nothing to mask.
func looksXML(s string) bool {
	t := strings.TrimLeft(s, " \t\r\n")
	if len(t) < 2 || t[0] != '<' {
		return false
	}
	c := t[1]
	return c == '?' || c == '!' || c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// maskStored is the credential mask of one stored value: MaskXML for an XML document, MaskCredentials otherwise.
func maskStored(s string) string {
	if looksXML(s) {
		return MaskXML(s)
	}
	return MaskCredentials(s)
}

// litSpan is one string literal of a text, by byte offsets: start (its prefix letter or its opening quote), end (after
// its closing quote; the text's end when unterminated).
type litSpan struct{ start, end int }

// literalSpans lists the top-level string literals of s in one pass, as normalizeSQL reads them: comments (-- to the
// end of the line, /* */ nested) and double-quoted identifiers are skipped, '...' doubles a quote, E'...' takes
// backslash escapes, N'...' / B'...' / X'...' are prefixed forms, $tag$...$tag$ matches its tag exactly; an
// unterminated literal runs to the end. Every delimiter is ASCII, so byte offsets are safe in UTF-8 text.
func literalSpans(s string) []litSpan {
	var out []litSpan
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		switch {
		case c == '-' && i+1 < n && s[i+1] == '-':
			for i < n && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && s[i+1] == '*':
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case s[i] == '/' && i+1 < n && s[i+1] == '*':
					depth++
					i += 2
				case s[i] == '*' && i+1 < n && s[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
		case c == '"':
			j := i + 1
			for j < n && (s[j] != '"' || (j+1 < n && s[j+1] == '"')) {
				if s[j] == '"' {
					j++
				}
				j++
			}
			i = j + 1
		default:
			if j, ok := literalAtB(s, i); ok {
				out = append(out, litSpan{i, j})
				i = j
				continue
			}
			i++
		}
	}
	return out
}

func identByte(c byte) bool {
	return c == '_' || c == '$' || c == '@' || c == '#' || (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'z') || c >= 0x80
}

// literalAtB says whether a literal opens at s[i] and returns the index after it ('...', N'...', E'...', B'/X'...,
// $tag$...$tag$); a prefix letter that ends a longer word is not a prefix.
func literalAtB(s string, i int) (int, bool) {
	n := len(s)
	if i >= n {
		return i, false
	}
	identBefore := i > 0 && identByte(s[i-1])
	switch c := s[i]; {
	case c == '\'':
		return skipQuotedB(s, i, false), true
	case (c == 'N' || c == 'n' || c == 'B' || c == 'b' || c == 'X' || c == 'x') && i+1 < n && s[i+1] == '\'' && !identBefore:
		return skipQuotedB(s, i+1, false), true
	case (c == 'E' || c == 'e') && i+1 < n && s[i+1] == '\'' && !identBefore:
		return skipQuotedB(s, i+1, true), true
	case c == '$' && !identBefore && i+1 < n && (s[i+1] < '0' || s[i+1] > '9'):
		j := i + 1
		for j < n && (s[j] == '_' || (s[j]|0x20 >= 'a' && s[j]|0x20 <= 'z') || (j > i+1 && s[j] >= '0' && s[j] <= '9') || s[j] >= 0x80) {
			j++
		}
		if j < n && s[j] == '$' {
			tag := s[i : j+1]
			if end := strings.Index(s[j+1:], tag); end >= 0 {
				return j + 1 + end + len(tag), true
			}
			return n, true
		}
	}
	return i, false
}

// skipQuotedB is skipQuoted over bytes: the index after the literal whose quote is s[i].
func skipQuotedB(s string, i int, backslash bool) int {
	n := len(s)
	for j := i + 1; j < n; {
		switch {
		case backslash && s[j] == '\\':
			j += 2
		case s[j] == '\'':
			if j+1 < n && s[j+1] == '\'' {
				j += 2
				continue
			}
			return j + 1
		default:
			j++
		}
	}
	return n
}

// enclosing is the literal that holds offset p after its opening quote (start < p < end), if any.
func enclosing(spans []litSpan, p int) (litSpan, bool) {
	k := sort.Search(len(spans), func(i int) bool { return spans[i].end > p })
	if k < len(spans) && spans[k].start < p {
		return spans[k], true
	}
	return litSpan{}, false
}

// closeAt is where the enclosing literal's body ends: its closing quote, or the text's end when unterminated.
func closeAt(s string, l litSpan) int {
	if l.end > 0 && l.end <= len(s) && s[l.end-1] == '\'' && l.end-1 > l.start {
		return l.end - 1
	}
	return l.end
}

// innerValue is the value that starts at p inside an enclosing literal: one in T-SQL's doubled quotes (up to the pair
// that closes it - an escaped quote inside it is four quotes - or the literal's end), one in square brackets (Red Gate
// SQL Backup's PASSWORD = [...]: up to its ], ]] inside, or the literal's end; a word right after the ] is the value's
// too - a bare password opening with '[' and holding a ] - so it reads on to the stop set), else a bare word up to a
// space, ; , ) " or a quote. The end offset and whether it is the doubled-quote form; ok false = no value. (Before,
// the doubled value ended at the first pair and the bracketed one
// at a space, comma or quote, so the mask took a prefix and left the key; jobmask's valDoubled and valBracket read them
// so.)
func innerValue(s string, p, stop int) (end int, doubled bool, ok bool) {
	if p >= stop {
		return p, false, false
	}
	if s[p]|0x20 == 'n' && strings.HasPrefix(s[p+1:stop], "''") {
		return innerValue(s, p+1, stop) // N''...'': the prefix goes with the value
	}
	if strings.HasPrefix(s[p:stop], "''") {
		for i := p + 2; i < stop; {
			if strings.HasPrefix(s[i:stop], "''''") {
				i += 4 // an escaped quote inside the value
				continue
			}
			if strings.HasPrefix(s[i:stop], "''") {
				return i + 2, true, true
			}
			i++
		}
		return stop, true, true
	}
	if s[p] == '[' {
		for i := p + 1; i < stop; i++ {
			if s[i] == ']' {
				if i+1 < stop && s[i+1] == ']' {
					i++ // ]] inside the value
					continue
				}
				j := i + 1 // the later end wins: a word right after the ] is the value's too
				for j < stop && !strings.ContainsRune(valueStops, rune(s[j])) {
					j++
				}
				return j, false, true
			}
		}
		return stop, false, true
	}
	if s[p] == '"' { // a value in double quotes (an OLE DB connection string's Pwd="..."): to its closing quote, quotes included
		return dquoteEnd(s, p, stop), false, true
	}
	j := p
	for j < stop && !strings.ContainsRune(valueStops, rune(s[j])) {
		j++
	}
	return j, false, j > p
}

// dquoteEnd is the offset after the value in double quotes that opens at s[p] (a quote inside it doubled), or stop when
// it never closes before it.
func dquoteEnd(s string, p, stop int) int {
	for i := p + 1; i < stop; i++ {
		if s[i] != '"' {
			continue
		}
		if i+1 < stop && s[i+1] == '"' {
			i++
			continue
		}
		return i + 1
	}
	return stop
}

// valueStops ends a bare value inside a literal (innerValue): a space, ; , ) " or a quote.
const valueStops = " \t\r\n;,)\"'"

type edit struct {
	from, to int
	with     string
}

// apply makes non-overlapping edits (in offset order; an edit overlapping an earlier one is dropped).
func apply(s string, eds []edit) string {
	if len(eds) == 0 {
		return s
	}
	sort.SliceStable(eds, func(i, j int) bool { return eds[i].from < eds[j].from })
	var b strings.Builder
	b.Grow(len(s))
	at := 0
	for _, e := range eds {
		if e.from < at || e.to < e.from {
			continue
		}
		b.WriteString(s[at:e.from])
		b.WriteString(e.with)
		at = e.to
	}
	b.WriteString(s[at:])
	return b.String()
}

// maskLiteralsIn masks every literal in s[from:to]: inside an enclosing literal the doubled-quote ones,
// outside it the top-level ones.
func maskLiteralsIn(s string, spans []litSpan, from, to int, eds []edit) []edit {
	if l, in := enclosing(spans, from); in {
		stop := closeAt(s, l)
		if to > stop {
			to = stop
		}
		for p := from; p < to; {
			if strings.HasPrefix(s[p:to], "''") {
				end, _, _ := innerValue(s, p, to)
				eds = append(eds, edit{p, end, "''" + masked + "''"})
				p = end
				continue
			}
			p++
		}
		return eds
	}
	// outside a literal: every literal that opens in the range, found by walking it (the span list skips "..." regions,
	// where a plan's StatementText keeps its statement)
	for p := from; p < to; {
		if e, ok := literalAtB(s, p); ok {
			eds = append(eds, edit{p, e, "'" + masked + "'"})
			p = e
			continue
		}
		p++
	}
	return eds
}

// maskCalls masks the literals of a key-taking function call (to its closing parenthesis, or the end), then SQL
// Server's calls that take a password by position (textpolicy_tsql.go).
func maskCalls(s string) string {
	fl := maskFuncRE.FindAllStringIndex(s, -1)
	if fl == nil && !maskProcRE.MatchString(s) && !maskRowsetRE.MatchString(s) {
		return s
	}
	spans := literalSpans(s)
	var eds []edit
	for _, loc := range fl {
		open := loc[1] // after '('
		stop := len(s)
		if l, in := enclosing(spans, loc[0]); in {
			stop = closeAt(s, l)
		}
		depth, j := 1, open
		for j < stop && depth > 0 {
			if e, ok := literalAtB(s, j); ok && !isInside(spans, loc[0]) {
				j = e
				continue
			}
			if strings.HasPrefix(s[j:stop], "''") {
				end, _, _ := innerValue(s, j, stop)
				j = end
				continue
			}
			switch s[j] {
			case '(':
				depth++
			case ')':
				depth--
			}
			j++
		}
		eds = maskLiteralsIn(s, spans, open, j, eds)
	}
	eds = maskProcs(s, spans, eds)
	eds = maskRowsets(s, spans, eds)
	return apply(s, eds)
}

func isInside(spans []litSpan, p int) bool { _, in := enclosing(spans, p); return in }

// maskKeywordValues masks the literal or 0x value after a password keyword. Outside a literal: a literal that opens
// right after the keyword; the =-less PASSWORD only after ROLE / USER / GROUP / WITH / ENCRYPTED / UNENCRYPTED.
// Inside one: a value in doubled quotes, or (after an =) a bare word; never the enclosing literal's closing quote.
func maskKeywordValues(s string) string {
	locs := maskKeywordRE.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	spans := literalSpans(s)
	var eds []edit
	for _, loc := range locs {
		kw, at := loc[0], loc[1]
		word := strings.ToUpper(strings.TrimSpace(s[kw:min(kw+8, len(s))]))
		bare := strings.HasPrefix(word, "PASSWORD") && loc[2] < 0 // PASSWORD without its =
		byForm := strings.HasPrefix(word, "IDENTIFI")
		if l, in := enclosing(spans, kw); in {
			stop := closeAt(s, l)
			if !bare {
				at = skipToValue(s, at, stop)
			}
			end, doubled, ok := pairValue(s, at, stop)
			if !ok || ((bare || byForm) && !doubled) {
				continue
			}
			if !doubled && s[at] != '[' && s[at] != '"' {
				if _, semi := semicolonValue(s, true, l.start, kw, at, stop); semi {
					continue // the pair rule's: it reads the value to the next ';'
				}
			}
			if bare && !maskRoleCtxRE.MatchString(s[l.start:kw]) {
				continue
			}
			if doubled {
				eds = append(eds, edit{at, end, "''" + masked + "''"})
			} else {
				eds = append(eds, edit{at, end, masked})
			}
			continue
		}
		if bare && !maskRoleCtxRE.MatchString(s[max(0, kw-200):kw]) {
			continue
		}
		if !bare {
			at = skipToValue(s, at, len(s))
		}
		if e, ok := literalAtB(s, at); ok {
			eds = append(eds, edit{at, e, "'" + masked + "'"})
			continue
		}
		if at+2 < len(s) && s[at] == '0' && (s[at+1] == 'x' || s[at+1] == 'X') && isHexB(s[at+2]) {
			j := at + 2
			for j < len(s) && isHexB(s[j]) {
				j++
			}
			eds = append(eds, edit{at, j, "'" + masked + "'"})
		}
	}
	return apply(s, eds)
}

func isHexB(c byte) bool { return (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'f') }

// maskPairs masks the value of a password-named key = value, key: value or key => value. Inside a literal: a
// doubled-quote value or a bare word; outside: a "..." value, a literal, or a bare word. A '::' cast is not a pair, and
// a value already masked is left as it is.
func maskPairs(s string) string {
	locs := maskPairRE.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	spans := literalSpans(s)
	var eds []edit
	for _, loc := range locs {
		at := loc[1]
		if s[loc[2]:loc[3]] == ":" && ((loc[3] < len(s) && s[loc[3]] == ':') || (loc[2] > 0 && s[loc[2]-1] == ':')) {
			continue // password::text is a cast
		}
		var end int
		var with string
		equals := s[loc[2]:loc[3]] == "="
		if l, in := enclosing(spans, loc[0]); in {
			stop := closeAt(s, l)
			at = skipToValue(s, at, stop)
			e, doubled, ok := pairValue(s, at, stop)
			end, with = e, masked
			if doubled {
				with = "''" + masked + "''"
			} else if equals && (at >= stop || s[at] != '"') {
				if v, semi := semicolonValue(s, true, l.start, loc[0], at, stop); semi && v > end {
					end, ok = v, true
				}
			}
			if equals && !doubled && l.end > stop && strings.TrimSpace(s[end:stop]) == "" {
				eds = joinedPieces(s, l, !ok, eds)
			}
			if !ok {
				continue
			}
		} else {
			at = skipToValue(s, at, len(s))
			switch {
			case at < len(s) && s[at] == '"':
				end = dquoteEnd(s, at, len(s))
				with = masked
			default:
				if e, ok := literalAtB(s, at); ok {
					end, with = e, "'"+masked+"'"
				} else {
					end = at
					for end < len(s) && !strings.ContainsRune(" \t\r\n;,()'\"", rune(s[end])) {
						end++
					}
					if equals {
						if v, semi := semicolonValue(s, false, 0, loc[0], at, len(s)); semi && v > end {
							end = v
						}
					}
					with = masked
				}
			}
		}
		if end <= at || maskedWhole(s[at:end]) || maskNoValueRE.MatchString(s[at:end]) {
			continue
		}
		eds = append(eds, edit{at, end, with})
	}
	return apply(s, eds)
}

// maskedWhole: v is a mark and nothing more but the quotes or brackets around it. A mark with text after it is a value
// an earlier mask read to its first blank.
func maskedWhole(v string) bool { return strings.Trim(v, `'"[]nNeE`) == masked }

// maskArgs masks a command line's password switch: -P inside a sqlcmd / bcp / osql / isql command (the command word
// before it in the same literal, or in the text when outside one), /P the same way but for bcp, which takes no '/', and
// not where a switch that takes a file stands before it (-i /Prod/a.sql); -Password, -pw and -pwd anywhere.
func maskArgs(s string) string {
	locs := maskArgRE2.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	spans := literalSpans(s)
	var eds []edit
	for _, loc := range locs {
		sw := s[loc[2]:loc[3]]
		at := loc[1]
		l, in := enclosing(spans, loc[2])
		if sw == "-P" || sw == "/P" {
			ctx, cmd := s[:loc[2]], maskCmdRE
			if in {
				ctx = s[l.start:loc[2]]
			}
			if sw == "/P" {
				cmd = maskCmdSlashRE
				if maskFileSwRE.MatchString(ctx) {
					continue
				}
			}
			if !cmd.MatchString(ctx) {
				continue
			}
		}
		var end int
		var with = masked
		if in {
			e, _, ok := innerValue(s, at, closeAt(s, l))
			if !ok {
				continue
			}
			end = e
		} else {
			switch {
			case at < len(s) && s[at] == '"':
				end = dquoteEnd(s, at, len(s))
			case at < len(s) && s[at] == '\'':
				end = skipQuotedB(s, at, false)
			default:
				end = at
				for end < len(s) && !strings.ContainsRune(" \t\r\n", rune(s[end])) {
					end++
				}
			}
		}
		if end <= at || s[at:end] == masked || maskNoValueRE.MatchString(s[at:end]) {
			continue
		}
		eds = append(eds, edit{at, end, with})
	}
	return apply(s, eds)
}

// maskRowCredentials runs the credential mask over a row's text columns (credentialKeys), whatever the policy; a
// plan's JSON form (a map or a list) has every string inside it masked.
func maskRowCredentials(r Row) {
	for _, k := range credentialKeys {
		switch v := r[k].(type) {
		case string:
			if v != "" {
				m := ""
				if k == "detail" && r["kind_of"] == string(logparse.Deadlock) {
					m = maskDeadlock(v, maskStored)
				} else {
					m = maskStored(v)
				}
				if m != v {
					r[k] = m
				}
			}
		case map[string]any, []any:
			r[k] = maskAny(v)
		}
	}
}

var deadlockWaitsRE = regexp.MustCompile(`(?m)^Process ([0-9]+) waits for `)

// maskDeadlock is mask over a deadlock's detail, one part at a time: the wait lines, each statement, the CONTEXT lines. A
// password the server cut in one process's statement never takes the next one's text. A statement that ends open stays
// open where the mask closed its literal, so no reader takes the next line for the start of a statement it is not.
func maskDeadlock(detail string, mask func(string) string) string {
	pids := map[string]bool{}
	for _, m := range deadlockWaitsRE.FindAllStringSubmatch(detail, -1) {
		pids[m[1]] = true
	}
	var parts [][]string
	for _, l := range strings.Split(detail, "\n") {
		pid, _, stmt := strings.Cut(strings.TrimPrefix(l, "Process "), ":")
		if len(parts) == 0 || strings.HasPrefix(l, "CONTEXT:") || stmt && pids[pid] && strings.HasPrefix(l, "Process ") {
			parts = append(parts, nil)
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], l)
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		was := strings.Join(p, "\n")
		out[i] = mask(was)
		if out[i] != was && StatementOpen(was) && !StatementOpen(out[i]) {
			out[i] += " '"
		}
	}
	return strings.Join(out, "\n")
}

// maskAny masks every string of a decoded JSON value.
func maskAny(v any) any { return maskAnyWith(v, maskStored) }

func maskAnyWith(v any, mask func(string) string) any {
	switch x := v.(type) {
	case string:
		return mask(x)
	case map[string]any:
		for k, e := range x {
			x[k] = maskAnyWith(e, mask)
		}
	case []any:
		for i, e := range x {
			x[i] = maskAnyWith(e, mask)
		}
	}
	return v
}

// LiveTextKept says whether a statement read from a PostgreSQL server's log or from a live session (pg_stat_activity, an
// auto_explain plan, Performance Insights' texts) is kept under the policy: under full alone. Such a text is as the
// application sent it, one the server refused too, and a stray quote in it leaves no rule that tells its literals from the
// statement around them; so normalized keeps none of it, as none does. The statements pg_stat_statements holds are ones the
// server parsed: they keep their normalized form. An engine that is not known takes the stricter answer.
func LiveTextKept(engine, mode string) bool {
	return mode != "none" && (mode != "normalized" || engine != config.EnginePostgres && engine != "")
}

// lockWaitDetailRE is the DETAIL of the server's lock wait line (proc.c ProcSleep), process ids alone.
var lockWaitDetailRE = regexp.MustCompile(`^Process(?:es)? holding the lock: [0-9, ]*\. Wait queue: [0-9, ]*\.$`)

// liveText names the columns of a PostgreSQL collection that hold such text.
var liveText = map[string][]string{
	"activity": {"query", "query_hash"}, "vacuum": {"query"}, "pi": {"query", "statement", "sql_id"},
	"pgaudit": {"statement"},
}

// dropLiveText empties them where the policy keeps none (RunOnce, before the policy's own rewrite); a log event's own
// statement goes in that rewrite.
func dropLiveText(collection string, rows []Row, mode string) {
	if LiveTextKept(config.EnginePostgres, mode) {
		return
	}
	for _, r := range rows {
		for _, k := range liveText[collection] {
			if _, ok := r[k]; ok {
				r[k] = nil
			}
		}
	}
}

// ApplyTextPolicy is the instance's query-text policy for another engine's collector package: the same rewrite
// RunOnce applies to a PostgreSQL collection's rows. The engine is required: the text is normalized by its own
// engine's rules (F1 of the personal data mask: the compiler lists every caller).
func ApplyTextPolicy(rows []Row, mode, engine string) { applyTextPolicyFor(rows, mode, engine) }

// applyTextPolicy is a PostgreSQL collection's policy (RunOnce, the schema read).
func applyTextPolicy(rows []Row, mode string) { applyTextPolicyFor(rows, mode, config.EnginePostgres) }

// applyTextPolicy rewrites the text columns of rows in place according to mode; an unknown or empty
// mode is "full" (the credential mask alone). A row that keys its text by query_hash (activity) gets the hash of
// the normalized text under normalized, so identical shapes share one query_text row and the raw
// text's fingerprint is not kept, and no hash at all under none. The credential mask runs first under every mode
// (task 415): under full it is all that changes the text, and a server-side hash (query_hash under full) stays.
//
// Under normalized a text is normalized before any credential mask runs, not after (policyText): the normalizer takes every
// literal whole, where a mask that replaces a value inside one, or a value with its closing quote, would leave the text
// after it read inside out. So a log event's statement and detail reach this step as the server wrote them (LogEventRow),
// and the log's own mask runs here, under full alone.
func applyTextPolicyFor(rows []Row, mode, engine string) {
	for _, r := range rows {
		kind, _ := r["kind_of"].(string)
		if _, ok := r["road_form"]; ok && !LiveTextKept(engine, mode) { // a row of LogEventRow's
			r["statement"] = nil
		}
		switch mode {
		case "normalized":
			if s, ok := r["detail"].(string); ok && kind == string(logparse.LockWait) && !lockWaitDetailRE.MatchString(s) {
				r["detail"] = nil // not the server's sentence: an application's own RAISE
			}
			for _, k := range textPolicyKeys {
				if k == "detail" && (logparse.DetailIsMessage(logparse.Kind(kind)) || kind == string(logparse.Deadlock)) {
					continue
				}
				if s, ok := r[k].(string); ok {
					r[k] = policyText(engine, capLog(r, s))
				}
			}
		case "none":
		default:
			maskLogEvent(r)
			// a statement no server mask read before (Performance Insights' texts); one it did read stays as it is
			if engine == config.EnginePostgres {
				for _, k := range []string{"query", "statement"} {
					if s, ok := r[k].(string); ok && !looksXML(s) {
						r[k] = maskPasswordsWhole(s)
					}
				}
			}
		}
		if s, ok := r["detail"].(string); ok && kind == string(logparse.Deadlock) {
			r["detail"] = nilIfEmpty(DeadlockDetail(s, mode))
		}
		if mode == "normalized" { // these are their forms, masked: the other columns' mask leaves them
			forms := Row{}
			for _, k := range textPolicyKeys {
				if s, ok := r[k].(string); ok && (k != "detail" || !logparse.DetailIsMessage(logparse.Kind(kind))) {
					forms[k] = s
					delete(r, k)
				}
			}
			maskRowCredentials(r)
			for k, s := range forms {
				r[k] = s
			}
		} else {
			maskRowCredentials(r)
		}
		// the error log's rule first: jobText drops every row's message_template, the error log line's among them
		errorLogText(r, mode)
		jobText(r, mode)
	}
	if mode == "" || mode == "full" {
		for _, r := range rows {
			delete(r, "road_form") // under full a log event stores its message as read
			if engine == config.EnginePostgres {
				maskIndexTexts(r)
			}
		}
		return
	}
	for _, r := range rows {
		if engine == config.EnginePostgres { // SQL Server's schema read keeps its own (internal/mssql/schema.go)
			applyDefinitionPolicy(r, mode)
		}
		// the detail of a corruption event and of the pganalyze classes' events is the server's own message (a damaged
		// page, a temp file's size, a crash's signal, a conflict's reason: logparse keeps any statement text out of it,
		// in "statement", which follows the policy below), so it stays whole; a plan carries the statement's text and
		// literals and a normalized plan loses its shape and every number, so plans are stored under full only
		kind, _ := r["kind_of"].(string)
		if kind == "plan" {
			r["statement"] = nil
		}
		// a log event's message shape (logparse.MessageShape, 0079) masks quoted text, numbers and any token with a
		// digit or an @, but a free-text message can still carry words: none stores no message. An 'error' event's
		// detail quotes the server's DETAIL / CONTEXT lines (Key (email)=(...), Failing row contains (...)), which the
		// SQL normalizer cannot mask: normalized stores none of it (the message shape groups the event).
		// (log events only: a collector_error's message is the reason the run's note names, an AlwaysOn event's the server's)
		if _, has := r["message"]; has && mode == "none" && r["kind"] == "event" {
			r["message"] = nil
		}
		if kind == "error" && mode == "normalized" {
			r["detail"] = nil
		}
		for _, k := range textPolicyKeys {
			// a server message's detail stays whole here, and a deadlock's is its form already
			if k == "detail" && (logparse.DetailIsMessage(logparse.Kind(kind)) || kind == string(logparse.Deadlock)) {
				continue
			}
			v, ok := r[k]
			if !ok || v == nil {
				continue
			}
			if _, isStr := v.(string); !isStr {
				continue
			}
			if mode == "none" { // under normalized the text is its form already
				r[k] = nil
			}
		}
		if _, has := r["query_hash"]; has {
			switch mode {
			case "none":
				r["query_hash"] = nil
			case "normalized":
				if q, ok := r["query"].(string); ok && q != "" {
					r["query_hash"] = textHash(q)
				} else {
					r["query_hash"] = nil
				}
			}
		}
		// the road last: a PostgreSQL log event's words, whatever the rules above left of them
		roadText(r)
	}
}

// roadText is the road of the personal data mask, under normalized and none, for a PostgreSQL log event (a row of the
// two log readers, which carries the matcher's result as road_form, logparse.Event.Road). The message is the form of
// the one listed sentence that takes the event's first line whole, or logparse.RoadCut; a kind whose detail opens with
// that first line (the corruption reader's, the pganalyze classes', a checkpoint's, a failed login's and an error's)
// stores the form alone as its detail - none of its DETAIL, HINT or CONTEXT lines - and no detail when it is cut. The
// time is stored to the microsecond and the key is the 'road' key over the stored columns (logparse.RoadKey), so a
// second read of the same entry makes the same key. A slow statement and a plan have no message; their key's form is
// empty. The event keeps its kind, session, level and duration: no event is dropped.
func roadText(r Row) {
	v, has := r["road_form"]
	if !has {
		return
	}
	delete(r, "road_form")
	delete(r, logEventMaskedKey) // the key below is over the stored columns
	form, _ := v.(string)
	kind, _ := r["kind_of"].(string)
	if form == "" {
		r["message"] = nil
	} else {
		r["message"] = form
	}
	if roadDetailIsMessage(logparse.Kind(kind)) {
		if form == "" || form == logparse.RoadCut {
			r["detail"] = nil
		} else {
			r["detail"] = form
		}
	}
	// the mark: this row's message and detail are the road's forms, stored with the writer at hand (RoadDetailAtRead)
	r["road_stored"] = true
	at, _ := r["at"].(time.Time)
	at = logparse.RoadAt(at)
	r["at"] = at
	var pid *int
	if p, ok := r["pid"].(int); ok {
		pid = &p
	}
	var dur *float64
	if d, ok := r["duration_ms"].(float64); ok {
		dur = &d
	}
	level, _ := r["level"].(string)
	source, _ := r["source"].(string)
	r["event_key"] = logparse.RoadKey(logparse.RoadTag, kind, source, at, pid, level, dur, form)
}

// roadDetailIsMessage reports whether an event of this kind stores its first message line at the head of its detail
// (logparse.DetailIsMessage's kinds, and a failed login's and an error's).
func roadDetailIsMessage(k logparse.Kind) bool {
	return logparse.DetailIsMessage(k) || k == logparse.AuthFail || k == logparse.Error
}

// RoadDetailKind reports whether a log event of this kind stores its first message line as its detail under the
// road (roadDetailIsMessage): the web's read rule reads such a detail by RoadDetailAtRead.
func RoadDetailKind(kind string) bool { return roadDetailIsMessage(logparse.Kind(kind)) }

// RoadDetailAtRead is a road kind's stored detail as the capture would have stored it under normalized and none (the
// web's read rule, TEXT-NOW): the form of its first line when a listed sentence takes it whole, else no detail. marked
// is the row's road_stored: the capture stored the detail by the road, with the event's writer at hand
// (logparse.RoadStoredBy), so it is a form already and reads as itself (the road is idempotent on its forms:
// TestRoadDetailAtReadIdempotent). An unmarked detail (stored under full, the line as read, a typed name in it, or by a
// collector that wrote no mark) with no writer at hand reads by logparse.RoadFormUnchecked, and a sentence whose
// writer is bound (the postmaster's, the checkpointer's, the archiver's, an autovacuum worker's) keeps no detail - a
// doubt cuts.
func RoadDetailAtRead(detail string, marked bool) (string, bool) {
	return RoadDetailAtReadBy(detail, marked, nil)
}

// RoadDetailAtReadBy is RoadDetailAtRead with the writer the row stored (its level, pid and whether its prefix named a
// session, as the capture read them): an unmarked detail is read by logparse.RoadFormBy, as the capture reads a line.
// who nil (a row with no level, stored before 0079) is no writer at hand.
func RoadDetailAtReadBy(detail string, marked bool, who *logparse.RoadWho) (string, bool) {
	first, _, _ := strings.Cut(detail, "\n")
	var f string
	var ok bool
	switch {
	case marked:
		f, ok = logparse.RoadForm(first)
	case who != nil:
		f, ok = logparse.RoadFormBy(first, *who)
	default:
		f, ok = logparse.RoadFormUnchecked(first)
	}
	if !ok {
		return "", false
	}
	return f, true
}

// DeadlockDetail is a PostgreSQL deadlock's stored detail by the policy: under normalized and none the server's wait lines
// and the CONTEXT sentence with no name (logparse.DeadlockDetail), no statement (LiveTextKept); under full the text as
// read. "" is no detail.
func DeadlockDetail(detail, mode string) string {
	if mode == "normalized" || mode == "none" {
		return logparse.DeadlockDetail(detail)
	}
	return detail
}

// deadlockFolded is a deadlock's detail as the versions before DeadlockDetail stored it under normalized: every number
// '?' and the lines on one. It tells no process from another.
var deadlockFolded = regexp.MustCompile(`^Process \? waits for [A-Za-z]+ on [^\n]+; blocked by process \?`)

// DeadlockDetailAtRead is DeadlockDetail for the web's read rule (TEXT-NOW): a detail stored under full reads under
// normalized and none as the capture would have stored it, and a stored form as itself. A detail an earlier version
// stored under normalized shows its wait lines there (logparse.DeadlockFoldedWaits), and nothing under none.
func DeadlockDetailAtRead(detail, mode string) string {
	if deadlockFolded.MatchString(detail) {
		if mode == "normalized" {
			return logparse.DeadlockFoldedWaits(detail)
		}
		return ""
	}
	return DeadlockDetail(detail, mode)
}

// StatementOpen says whether a PostgreSQL statement's text ends inside a literal, a comment or a quoted name.
func StatementOpen(s string) bool {
	closer, _ := sqllex.Open(s)
	return closer != ""
}

// NormalizeSQL is the collector's normalizer for the web's read rule (TEXT-NOW, internal/web/textread.go): a text
// stored under full and read while the instance's policy is normalized is shown as the collector would have stored it.
func NormalizeSQL(engine, s string) string { return policyText(engine, s) }

// jobText is B2 of the personal data mask: a job run's output and a job's last message are a step's or a server's text,
// never a statement. Under none none of them. Under normalized a SQL Server history row (it carries history_id) keeps
// the server's own template for its number - message_template, sys.messages' text for 1 to 49999 read in the same
// history read - and nothing else: a number of 50000 or more, an ad hoc RAISERROR, an outcome line and DBA Dash's
// import (no sys.messages at hand: fail closed) keep none; pg_cron's return_message and pgAgent's output (a run row of
// a scheduler) and SQL Server's last_message keep none. Under full the text whole. message_template never reaches the
// import.
func jobText(r Row, mode string) {
	tmpl, _ := r["message_template"].(string)
	delete(r, "message_template")
	if mode != "none" && mode != "normalized" {
		return
	}
	if _, isHistory := r["history_id"]; isHistory {
		if _, has := r["message"]; has {
			if mode == "normalized" && tmpl != "" {
				r["message"] = tmpl
			} else {
				r["message"] = nil
			}
		}
	}
	kind, _ := r["kind"].(string)
	if _, has := r["return_message"]; has && kind == "run" && r["scheduler"] != nil {
		r["return_message"] = nil
	}
	if _, has := r["output"]; has && r["step_log_id"] != nil { // a pgAgent step's output, as a run's
		r["output"] = nil
	}
	if _, has := r["last_message"]; has && kind == "job" {
		r["last_message"] = nil
	}
}

// errorLogText is a SQL Server error log line (a row with a line_key) by the policy (B3 of the personal data mask,
// with F9 and F10): under none no message. Under normalized: a line the instance's own strings found (custom, read
// first) stores nothing whatever its class; a deadlock graph's line (marked by the read) nothing; a numbered line from
// 1 to 49999 the server's own template for its number (read beside it from sys.messages) and nothing without one; a
// number of 50000 or more nothing (a user-defined message is the application's own text); a line with no number of the
// broad class nothing; a line of the server's own classes its shape. Time, number, severity, class and the matched
// strings stay under every policy; the template and the mark never reach the repository.
func errorLogText(r Row, mode string) {
	if _, isLog := r["line_key"]; !isLog {
		return
	}
	tmpl, _ := r["message_template"].(string)
	dl, _ := r["deadlock"].(bool)
	delete(r, "message_template")
	delete(r, "deadlock")
	if _, has := r["message"]; !has || mode != "none" && mode != "normalized" {
		return
	}
	if mode == "none" {
		r["message"] = nil
		return
	}
	var n int64
	switch x := r["error_number"].(type) {
	case int64:
		n = x
	case int32:
		n = int64(x)
	case int:
		n = int64(x)
	}
	custom, _ := r["custom"].(bool)
	class, _ := r["class"].(string)
	msg, _ := r["message"].(string)
	switch {
	case custom, dl:
		r["message"] = nil
	case n >= 1 && n <= 49999:
		if tmpl != "" {
			r["message"] = tmpl
		} else {
			r["message"] = nil
		}
	case n != 0, class == "general", class == "":
		r["message"] = nil
	default:
		r["message"] = logparse.MessageShape(msg)
	}
}

// normalizeSQLFor is the normalizer of the text's own engine: PostgreSQL's rules for a PostgreSQL instance's text,
// T-SQL's for a SQL Server instance's.
func normalizeSQLFor(engine, s string) string {
	if engine == config.EnginePostgres {
		return normalizeSQL(s)
	}
	// SQL Server's text, and a text whose engine is not known (the stricter rules): T-SQL's runs first, then the
	// shared normalizer
	tsql, names := tsqlRuns(cutAtMask(s))
	out, _, _ := sqllex.Normalize(tsql, false)
	if len(names) == 0 {
		return out
	}
	pairs := make([]string, 0, 2*len(names))
	for i, n := range names {
		pairs = append(pairs, tsqlNameMark(i), n)
	}
	return strings.NewReplacer(pairs...).Replace(out)
}

// tsqlRuns readies SQL Server text for the shared normalizer (F2 and F3 of the personal data mask): a [..] run - a
// name, ]] a ] inside it - stands as a mark of letters alone (tsqlNameMark) and is put back whole after, so an
// apostrophe, a double quote or a digit inside it is never read; a double-quoted run becomes an empty string literal
// (two apostrophes) and so ? (B1 always
// cut: under QUOTED_IDENTIFIER OFF it is a string, and no session fact is read to tell). A '..' or N'..' string, a --
// comment and a /* */ comment (T-SQL nests them) pass through as they are, for the normalizer's own rules.
func tsqlRuns(s string) (string, []string) {
	in := []rune(s)
	n := len(in)
	var out strings.Builder
	var names []string
	for i := 0; i < n; {
		c := in[i]
		switch {
		case c == '\'':
			j := i + 1
			for j < n {
				if in[j] == '\'' {
					if j+1 < n && in[j+1] == '\'' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString(string(in[i:j]))
			i = j
		case c == '-' && i+1 < n && in[i+1] == '-':
			j := i
			for j < n && in[j] != '\n' {
				j++
			}
			out.WriteString(string(in[i:j]))
			i = j
		case c == '/' && i+1 < n && in[i+1] == '*':
			j, depth := i+2, 1
			for j < n && depth > 0 {
				switch {
				case in[j] == '/' && j+1 < n && in[j+1] == '*':
					depth++
					j += 2
				case in[j] == '*' && j+1 < n && in[j+1] == '/':
					depth--
					j += 2
				default:
					j++
				}
			}
			out.WriteString(string(in[i:j]))
			i = j
		case c == '[':
			j := i + 1
			for j < n {
				if in[j] == ']' {
					if j+1 < n && in[j+1] == ']' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString(tsqlNameMark(len(names)))
			names = append(names, string(in[i:j]))
			i = j
		case c == '"':
			j := i + 1
			for j < n {
				if in[j] == '"' {
					if j+1 < n && in[j+1] == '"' {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			out.WriteString("''")
			i = j
		default:
			out.WriteRune(c)
			i++
		}
	}
	return out.String(), names
}

// tsqlNameMark is the i-th bracketed name's stand-in: letters alone (the normalizer keeps a word with no digit as it
// is), a prefix no statement holds by chance
func tsqlNameMark(i int) string {
	b := []byte("PgvTsqlName")
	for {
		b = append(b, byte('a'+i%26))
		i /= 26
		if i == 0 {
			break
		}
	}
	return string(b) + "Z"
}

// textHash keys normalized text: FNV-64a as a signed 64-bit value (the column is bigint). It differs
// from the server-side hashtextextended used under full, so a repository that switches modes keeps two
// key spaces; each row joins its own text row either way.
func textHash(s string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return int64(h.Sum64())
}

// normalizeSQL rewrites one statement in a single pass over its runes: comments (-- to the end of the line, /* */
// nested) are dropped, string literals ('..' with ” doubling, E'..' with backslash escapes, B'..' X'..' N'..' U&'..',
// $tag$..$tag$ with the tag matched exactly), numbers (not a parameter $n, not part of an identifier; '_' between
// digits), 0x / 0o / 0b literals and money with a decimal point ($12.50) become ?, double-quoted identifiers stay
// whole, whitespace collapses to one space, and IN (?, ?, ...) collapses to IN (?). One pass, so an unpaired quote
// inside a comment or an escaped quote inside a string never desynchronises what follows. A text rule, not a parser: it
// is meant to keep data out of the repository, not to produce pg_stat_statements' exact form.
//
// A text a mask went over before (the server's own maskSQL on a live session's, a row stored under full) is read up to its
// first <masked>: before it stands the text as written, after it the mask may have taken a quote with the password, and
// nothing then tells a literal from the statement around it. The rest is not kept.
func normalizeSQL(s string) string {
	t, _ := normalizeSQLOpen(s)
	return t
}

// normalizeSQLOpen is PostgreSQL's normalizeSQL, and whether the text ends open: inside a literal, a block comment or a
// quoted name (a statement cut there, or a line taken for its end that is not), or at a <masked>.
func normalizeSQLOpen(s string) (text string, open bool) {
	kept := cutAtMask(s)
	t, closer, _ := sqllex.Normalize(kept, true)
	return t, closer != "" || kept != s
}

// cutAtMask is s up to its first <masked>, that one kept.
func cutAtMask(s string) string {
	if i := strings.Index(s, masked); i >= 0 {
		return s[:i+len(masked)]
	}
	return s
}

// policyText is a statement as normalized keeps it: normalized first, the literals whole, and only then the credential
// mask, over what stands outside them (a bare word, a command line), up to its first <masked>. So a stored text read
// again gives itself.
func policyText(engine, s string) string {
	t, _ := policyTextOpen(engine, s)
	return t
}

func policyTextOpen(engine, s string) (text string, open bool) {
	s = maskKeyBlocks(s)
	if engine == config.EnginePostgres {
		text, open = normalizeSQLOpen(s)
	} else {
		text = normalizeSQLFor(engine, s)
	}
	if strings.Contains(text, "://") && maskURIRE2.MatchString(s) {
		// a URI outside a literal whose password holds a comment's opening: masked before the comment is dropped
		if text = normalizeSQLFor(engine, maskURIRE2.ReplaceAllString(s, "${1}"+masked+"${3}")); !strings.Contains(text, "://") {
			open = true
		}
	}
	if m := cutAtMask(MaskCredentials(text)); m != text {
		return m, true
	}
	return text, open || strings.Contains(text, masked)
}
