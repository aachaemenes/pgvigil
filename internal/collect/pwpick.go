package collect

import (
	"fmt"
	"strings"
)

// pwPickWords are the words one of which every text the password mask changes holds (maskPasswords: PASSWORD or
// IDENTIFIED BY before a literal, a $n or a dollar quote, a password=, passfile=, sslkey=, sslpassword= or pwd= pair,
// a URL's '://', the bare PASSWORD after CREATE or ALTER and a role, a user or a group, and the T-SQL forms' words:
// secret, sp_addlogin, sp_password, sp_addlinkedsrvlogin, sp_addapprole, sp_setapprole, sp_approlepassword, passphrase,
// decryptbycert, decryptbyasymkey, decryptbykeyautoasymkey, decryptbykeyautocert, signbyasymkey, signbycert,
// certprivatekey, sp_change_users_login, sp_xp_cmdshell_proxy_account, the client tools sqlcmd, bcp and osql (a
// command line's -P), openrowset, opendatasource; pwdcompare and
// pwdencrypt are picked by pwd, sp_control_dbmasterkey_password by password; a key-taking call's name before its '(', a
// comment or the mark's '<' that its cut leaves - 'crypt' and the letters after it, hmac, signby - (pwKeyCallRE); and
// 'private key', a private key block's BEGIN line, which its mask keeps), in lower case, in the server's regular expression syntax. The mask's (?i) is Go's, which matches 's' to U+017F (long s) and 'k' to U+212A
// (the Kelvin sign); whether the server's ~* does so depends on the database's collation, so each such letter of a
// word is spelt with its partner. The constant holds the two partners as letters; every statement carries
// pwPickWordsSQL, where they are the server's regular expression escapes, so no byte outside ASCII enters it.
const pwPickWords = `(pa[sſ][sſ]word|identified|pa[sſ][sſ]file|[sſ][sſ]l[kK]ey|pwd|://|[sſ]ecret|[sſ]p_addlogin|[sſ]p_addlin[k` + "K" + `]ed[sſ]rvlogin|[sſ]p_addapprole|[sſ]p_[sſ]etapprole|pa[sſ][sſ]phra[sſ]e|decryptbycert|decryptbya[sſ]ym[k` + "K" + `]ey|decryptby[k` + "K" + `]eyautoa[sſ]ym[k` + "K" + `]ey|decryptby[k` + "K" + `]eyautocert|[sſ]ignbya[sſ]ym[k` + "K" + `]ey|[sſ]ignbycert|certprivate[k` + "K" + `]ey|[sſ]p_change_u[sſ]er[sſ]_login|[sſ]p_xp_cmd[sſ]hell_proxy_account|[sſ]qlcmd|bcp|o[sſ]ql|openrow[sſ]et|opendata[sſ]ource|` +
	`crypt[a-z_ſ` + "K" + `]*"?[ \t\n\r\f\v]*[(/<-]|hmac"?[ \t\n\r\f\v]*[(/<-]|[sſ]ignby|private [k` + "K" + `]ey)`

// pwPickWordsSQL is pwPickWords as a statement carries it: its two letters outside ASCII written as the server's
// regular expression escapes (regexEscape), so the statement holds ASCII bytes alone and reads in a database of any
// encoding; like every pattern of this package it is sent as sqlLit writes it, so it reads the same with
// standard_conforming_strings on or off.
var pwPickWordsSQL = strings.NewReplacer(string(rune(0x017f)), regexEscape(0x017f), string(rune(0x212a)), regexEscape(0x212a)).Replace(pwPickWords)

// regexEscape is r as the server's regular expression escape for one character by its code: a backslash (0x5c), 'u'
// and four hexadecimal digits.
func regexEscape(r rune) string { return fmt.Sprintf("%cu%04x", 0x5c, r) }
