-- 0742: the message shape's SQL twin takes F5's rule (design 5 of the personal data mask): an unclosed quote masks
-- the message from it to its END, as logparse.MessageShape does from this version.
--
--   1. pgvigil.log_shape_unclosed(msg, q, mask): the first line on which the quote q stands exactly once (after the
--      paired run, a line holds no q, one paired run or a single q) - the message is kept up to that quote and the
--      mask replaces the quote and everything after it, the later lines too. No such line: the message as it is.
--      logparse's unclosedTo is the same, line by line.
--   2. pgvigil.log_message_shape re-made (0079 its one maker): the same steps as 0079's in the same order, with the
--      unclosed double quote after the paired double-quote run and the unclosed single quote after the paired
--      single-quote run. An apostrophe in a word is an unclosed quote too ("don't" reads "don'..."): the named cost.
--
-- No literal in either body holds a backslash (chr(10) is the line break, '[(]' and '[)]' the parentheses, the white
-- space class its six characters by chr), so a migrate that pins a function whose source holds a backslash passes these
-- by and they stay inlined.
--
-- THE KEY AT THE UPGRADE: a stored event's message is the collector's shape, made when it was read, and is never made
-- again. So an event read before this version keeps its old shape, and a group whose shape held an unclosed quote (its
-- value then kept) splits at the upgrade: the events read before it in one group, the later ones in the masked group.
-- The twin is read only for an event stored before 0079 (no stored message), on its detail's first line, so such an
-- event's group follows the new rule from this version on.
--
-- JOIN LINE: 0079 is the twin's one maker on every head (the lead's heads read of 12-11 20:00); a branch that re-makes
-- log_message_shape later meets this file at the join and carries both steps of item 2.

-- 1.
CREATE OR REPLACE FUNCTION pgvigil.log_shape_unclosed(p_msg text, p_q text, p_mask text)
RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $fn$
  SELECT coalesce((
    SELECT left(p_msg, (x.off + strpos(x.l, p_q) - 1)::int) || p_mask
      FROM (SELECT t.l, t.n,
                   coalesce(sum(length(t.l) + 1) OVER (ORDER BY t.n ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0) AS off
              FROM regexp_split_to_table(p_msg, chr(10)) WITH ORDINALITY AS t(l, n)) x
     WHERE length(x.l) - length(replace(x.l, p_q, '')) = 1
     ORDER BY x.n
     LIMIT 1), p_msg)
$fn$;

-- 2. the same rules in the same order as logparse.MessageShape (ASCII classes: a PostgreSQL class would follow the
-- locale); the greedy runs are the whole RE's greediness (its first quantifier), as in Go
CREATE OR REPLACE FUNCTION pgvigil.log_message_shape(p_msg text)
RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $fn$
  SELECT left(btrim(regexp_replace(
           regexp_replace(
             regexp_replace(
               pgvigil.log_shape_unclosed(
                 regexp_replace(
                   pgvigil.log_shape_unclosed(
                     regexp_replace(
                       regexp_replace(p_msg, ' at character [0-9]+$', ''),
                     '"[^' || chr(10) || ']*"', '"..."', 'g'),
                   '"', '"...'),
                 $re$'[^$re$ || chr(10) || $re$]*'$re$, $re$'...'$re$, 'g'),
               $re$'$re$, $re$'...$re$),
             '[(][0-9]+(,[0-9]+)*[)]', '(...)', 'g'),
           '[A-Za-z0-9_.@$:/+-]*[0-9@][A-Za-z0-9_.@$:/+-]*', '...', 'g'),
         '[ ' || chr(9) || chr(10) || chr(11) || chr(12) || chr(13) || ']+', ' ', 'g'), ' '), 300)
$fn$;
