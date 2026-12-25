package logparse

import "testing"

// shapeUnclosedCases are F5's cases (design 5): an unclosed quote - a quote the paired run left alone, the only one of
// its kind on its line - masks the message from it to its END, the double quote's run first, then the single quote's.
// The repository's store row (internal/repo, TestLogMessageShapeTwinOnAStore) reads the SQL twin
// (pgvigil.log_message_shape, 0742) on the same cases, copied there.
var shapeUnclosedCases = []struct{ In, Want string }{
	{`invalid input syntax for type integer: "abc`, `invalid input syntax for type integer: "...`},
	{`role "ann.lee@example.com does not exist`, `role "...`},
	{`unterminated quoted string at or near "'ann.lee"`, `unterminated quoted string at or near "..."`}, // a guard: paired
	{`value 'abc`, `value '...`},
	{`don't do that`, `don'...`}, // the named cost: an apostrophe is an unclosed quote
	{"first line \"abc\nsecond \"x\" line", `first line "...`},
	{"line one \"a\" ok\nline two \"b", `line one "..." ok line two "...`},
	{`quote 'x' then "y`, `quote '...' then "...`},
	{`a "b" c 'd`, `a "..." c '...`},
	{`token 5 "x`, `token ... "...`},
}

// TestMessageShapeUnclosedQuote: F5 - an unclosed quote masks to the end of the message (the paired runs as before).
func TestMessageShapeUnclosedQuote(t *testing.T) {
	for _, c := range shapeUnclosedCases {
		if got := MessageShape(c.In); got != c.Want {
			t.Errorf("SHAPEUNCLOSED: red - MessageShape(%q) = %q, want %q", c.In, got, c.Want)
		}
	}
}
