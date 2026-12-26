package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// StarWords stand for yaml's unknown anchor error. yaml reads a value written after '*' as a reference to an anchor
// and its error names that anchor: the text after the '*', which is the password itself where a password that
// begins with '*' is written without quotes. So the name is never printed; the line is, where the file shows it.
const StarWords = "a value written after '*' reads as a reference to an anchor, and the file has no anchor of that name (the name is not shown: it can be a secret; quote the value)"

// unknownAnchor is yaml.v3's own text for an alias with no anchor (decode.go: "unknown anchor '%s' referenced").
var unknownAnchor = regexp.MustCompile(`^yaml: unknown anchor '[^\n]*' referenced$`)

// StarError returns StarWords, with the line of the first alias the file's text does not define, in place of yaml's
// unknown anchor error; every other error, and nil, is returned as it came. b is the file's text.
func StarError(b []byte, err error) error {
	if err == nil || !unknownAnchor.MatchString(err.Error()) {
		return err
	}
	if n := starLine(string(b)); n > 0 {
		return fmt.Errorf("yaml: line %d: %s", n, StarWords)
	}
	return errors.New("yaml: " + StarWords)
}

// anchorRune is a rune yaml takes into an anchor's or an alias's name.
func anchorRune(r byte) bool {
	return r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// starLine is the 1-based line of the first '*' that starts a value outside quotes and a comment and names no '&'
// anchor of the file; 0 when none is found. It reads the text alone and never fails.
func starLine(s string) int {
	defined := map[string]bool{}
	type use struct {
		line int
		name string
	}
	var uses []use
	for i, ln := range strings.Split(s, "\n") {
		var quote byte
		for j := 0; j < len(ln); j++ {
			c := ln[j]
			if quote != 0 {
				switch {
				case quote == '"' && c == '\\':
					j++ // an escaped character, a quote among them
				case c == quote:
					quote = 0
				}
				continue
			}
			if c == '"' || c == '\'' {
				quote = c
				continue
			}
			if c == '#' && (j == 0 || ln[j-1] == ' ' || ln[j-1] == '\t') {
				break
			}
			if c != '&' && c != '*' {
				continue
			}
			// a node's start only: the line's start or a value's (after ': ', '- ', '[', '{' or ','), never a '*'
			// inside a plain value
			p := j - 1
			for p >= 0 && (ln[p] == ' ' || ln[p] == '\t') {
				p--
			}
			if p >= 0 && (p == j-1 && ln[p] != '[' && ln[p] != '{' && ln[p] != ',' || !strings.ContainsRune(":-[{,", rune(ln[p]))) {
				continue
			}
			k := j + 1
			for k < len(ln) && anchorRune(ln[k]) {
				k++
			}
			if k == j+1 {
				continue
			}
			if c == '&' {
				defined[ln[j+1:k]] = true
			} else {
				uses = append(uses, use{i + 1, ln[j+1 : k]})
			}
			j = k - 1
		}
	}
	for _, u := range uses {
		if !defined[u.name] {
			return u.line
		}
	}
	return 0
}
