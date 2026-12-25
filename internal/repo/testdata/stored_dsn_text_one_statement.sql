-- A connection string that did not parse was stored by earlier versions with the driver's own message, which repeats
-- the string's text after the fault: the part of a password after an unquoted space in the keyword form or after an
-- '&' in a URL's query (PostgreSQL's driver), or one character of a password and its place (SQL Server's driver).
-- Those texts are in collection_log.note, collection_dates.note, pooler_state.reason, actions_log.detail and
-- dbadash_repositories.reason, where every login granted pgvigil_reader - the web UI's, the alerts sender's,
-- Grafana's or the MCP reader's - can read them. This file rewrites, never
-- deletes, each such text: the part from the driver's message to its end is replaced by words that say it was
-- removed; the rest of the row is kept. A text without the message is left byte for byte, and a second run finds
-- nothing (the words hold no message). A table's own triggers do not fire for the rewrite - a rewritten note is no
-- new run - and are left in the state they were in.
--
-- The same places hold connect errors that PostgreSQL's driver printed with a part of a password in them: in a URL
-- the user and password end at the first '@' or '/', so a password holding an '@' or a '/' written as it is left
-- its tail in the database name or in the host name, and an '@' in a query value with no path before it put the
-- text after it in the host name, or, with no port, the text before it in the user name. Four more arms rewrite
-- those, each from the driver's opening 'failed to connect to `' (from the error itself where the text has none) to
-- the text's end: a database name holding an '@'; a host name holding an '@' (no DNS name holds one); since a host
-- taken from a query value carries no mark, every host name where no host of the string resolved - a real one
-- loses its name with the rest of the text; and a user name holding a '?'. The opening is read to its own closing
-- backquote-colon, so a name holding a backquote (one ending in one too) is cut with it; a cut takes its error's
-- earlier lines (a host that did not resolve before the one that matched) and never another error of the note,
-- which joins its errors on one line. A name holding a backquote-colon is not read as the driver wrote it.
--
-- A string that read as a URL but did not open with postgres:// or postgresql:// in lower case was read by the driver
-- as keyword=value text, and the text before its first '=' - the password in it - was sent to the server as a
-- setting's name; a server that refused the name repeated it, and that refusal was stored. A fifth arm rewrites a
-- server's line ('server error: ') that holds '://' - the URL in the name, in any language the server answers in -
-- from the driver's opening to the text's end; on the one-line form (a Unix-socket host, which gets no TLS attempt,
-- has its one error joined to the opening with a space) too, since the text it reads before the server's line holds
-- no opening, so what stands before the opening is kept.
--
-- In the keyword=value form a password's part after an unquoted space is read as another setting, its name the text
-- before the next '=' and its value the text after it; on a server that let the login in with no password check,
-- the server refused that setting at the connect and repeated a part of it, and the refusal was stored. A sixth arm
-- rewrites a server's line that refuses a setting at the connect - SQLSTATE 42704 (an unrecognized name), 42602 (an
-- invalid one), 22023 (a value the setting refuses, the value repeated), 42501 (a setting the login may not set) or
-- 55P02 (one set only at the server's start) - from the driver's opening to the text's end. 42501 at a connect is
-- also a database the login may not connect to; that text goes too, its words saying the server refused the
-- sign-in or a setting. A setting refused outside a connect (a query's own SET) has no server's line and is kept.

SET LOCAL standard_conforming_strings = on;

DO $$
DECLARE
  words constant text := 'a connection string that did not parse (its text was removed at the upgrade because it could hold a password)';
  connect_words constant text := 'a connect to the DBA Dash repository failed (the driver''s text was removed at the upgrade because, from a connection string whose password held a '';'' written as it is, it could repeat a part of the password; the next read writes the reason again)';
  -- the drivers' messages as stored: 'cannot parse `<the string>`: ...' (PostgreSQL's), and 'unexpected character
  -- <c> at index <n>' or 'unexpected end of braced value at index <n>' after the reader's 'dsn: ' (SQL Server's)
  mark constant text := '(cannot parse `|(dsn: )?unexpected (character .{1,4} at index [0-9]+|end of braced value at index [0-9]+))';
  -- the driver's opening 'failed to connect to `user=<u> database=<d>`:' (pgconn's ConnectError): the text between
  -- its backquotes is read as any text holding no backquote-colon pair, so a name holding a backquote, or ending in
  -- one, is read to the opening's own closing backquote-colon
  nc constant text := '([^`]|`+[^`:])*';
  opening constant text := 'failed to connect to `' || nc || '`*`:';
  -- from the opening to the line an arm matched: a space (the error on one line) or the error's earlier lines, each
  -- after the driver's line break and tab and holding no other error's opening, then a line break and a tab
  head constant text := '(' || opening || '( |(\n\t((?!failed to connect to `)[^\n])*)*\n\t))?';
  -- the connect errors' arms, in this order: what a text holds (the WHERE), where its cut starts, and the words
  arm_where constant text[] := ARRAY[
    'failed to connect to `' || nc || 'database=' || nc || '@' || nc || '`*`:',
    'lookup [^[:space:]:]*@',
    'hostname resolving error',
    'failed to connect to `user=[^ ]*[?]',
    'server error: ((?!failed to connect to `)[^\n])*://',
    'server error: ((?!failed to connect to `|\(SQLSTATE )[^\n])*\(SQLSTATE (?!(28P01|28000|3D000|53300|57P03)\))[^)\n]*\)',
    'unable to open tcp connection with host ''',
    '(^|: )provider .* not found'];
  arm_cut constant text[] := ARRAY[
    'failed to connect to `' || nc || 'database=' || nc || '@' || nc || '`*`:',
    head || '(hostname resolving error: )?lookup [^[:space:]:]*@',
    head || 'hostname resolving error',
    'failed to connect to `user=[^ ]*[?]',
    head || '((?!failed to connect to `)[^\n])*server error: ((?!failed to connect to `)[^\n])*://',
    head || '((?!failed to connect to `)[^\n])*server error: ((?!failed to connect to `|\(SQLSTATE )[^\n])*\(SQLSTATE (?!(28P01|28000|3D000|53300|57P03)\))[^)\n]*\)',
    'unable to open tcp connection with host ''',
    '(^|: )provider .* not found'];
  arm_words constant text[] := ARRAY[
    'a connection to a database named with an ''@'' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an ''@'' or a ''/'' written as it is, that name could hold a part of the password)',
    'a connection to a host named with an ''@'' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an ''@'' written as it is, that name held a part of the password)',
    'a host name did not resolve (the rest of this text, the name with it, was removed at the upgrade because, from a URL written with an ''@'' in a query value, that name could hold a part of the password)',
    'a connection with a user name holding a ''?'' failed (the rest of this text was removed at the upgrade because, from a URL with no port whose query value held an ''@'' written as it is, that name could hold a part of the password)',
    'a connection string that read as a URL but did not open with the postgres or postgresql scheme in lower case was sent to the server as a setting''s name and refused (the rest of this text was removed at the upgrade because that name held the string''s password)',
    'the server refused the sign-in, the connection or a setting named in the connection string at the connect (the rest of this text was removed at the upgrade because a server''s words at the connect can repeat a part of the connection string, and a part of a password written in the keyword=value form could stand in a setting''s name or value; the server''s own log holds its line)',
    'a connection to a SQL Server did not open (the rest of this text, the host and the port with it, was removed at the upgrade because, from a connection string whose password held a '';'' written as it is, that port could be a part of the password)',
    '\1a connection to a SQL Server named an authenticator the driver does not have (the rest of this text was removed at the upgrade because, from a connection string whose password held a '';'' written as it is, that name could be a part of the password)'];
  -- a plain test ahead of the patterns, so a text no pattern can match is not read by one: it holds each pattern's
  -- own literal opening - 'cannot parse `' and 'unexpected ' (the parse message), 'failed to connect to `' (arms 1
  -- and 4), 'lookup ' (arm 2), 'hostname resolving error' (arm 3), 'server error: ' (arms 5 and 6), 'unable to open
  -- tcp connection with host ''' (arm 7) and 'provider ' (arm 8) - so it passes over no text a pattern matches
  pre constant text := 'strpos(%1$I, ''cannot parse `'') > 0 OR strpos(%1$I, ''unexpected '') > 0'
    || ' OR strpos(%1$I, ''failed to connect to `'') > 0 OR strpos(%1$I, ''lookup '') > 0'
    || ' OR strpos(%1$I, ''hostname resolving error'') > 0 OR strpos(%1$I, ''server error: '') > 0'
    || ' OR strpos(%1$I, ''unable to open tcp connection with host '''''') > 0 OR strpos(%1$I, ''provider '') > 0';
  expr text;
  cond text;
  a int;
  c record;
  names text[];
  states text[];
  i int;
BEGIN
  FOR c IN SELECT * FROM (VALUES ('collection_log', 'note'), ('collection_dates', 'note'), ('pooler_state', 'reason'),
                                 ('actions_log', 'detail'), ('dbadash_repositories', 'reason')) AS v (tab, col)
  LOOP
    SELECT coalesce(array_agg(t.tgname::text ORDER BY t.tgname), '{}'), coalesce(array_agg(t.tgenabled::text ORDER BY t.tgname), '{}')
      INTO names, states
      FROM pg_trigger t
     WHERE t.tgrelid = format('pgvigil.%I', c.tab)::regclass AND NOT t.tgisinternal AND t.tgenabled <> 'D';
    FOR i IN 1 .. coalesce(array_length(names, 1), 0) LOOP
      EXECUTE format('ALTER TABLE pgvigil.%I DISABLE TRIGGER %I', c.tab, names[i]);
    END LOOP;
    -- one statement a table: its SET nests the arms in their order around the parse arm, so each reads the text the
    -- one before it left, as one statement after another would (a text two arms match from one opening - a lookup
    -- of a name holding an '@' in an error where no host resolved - takes the earlier arm's words); its WHERE writes
    -- only a row the plain test and then a pattern find
    expr := format('regexp_replace(%I, $1 || ''.*$'', $2)', c.col);
    cond := format('%I ~ $1', c.col);
    FOR a IN 1 .. array_length(arm_where, 1) LOOP
      expr := format('regexp_replace(%s, ($3)[%s] || ''.*$'', ($4)[%s])', expr, a, a);
      cond := cond || format(' OR %I ~ ($5)[%s]', c.col, a);
    END LOOP;
    EXECUTE format('UPDATE pgvigil.%I SET %I = %s WHERE (%s) AND (%s)', c.tab, c.col, expr, format(pre, c.col), cond)
      USING mark, words, arm_cut, arm_words, arm_where;
    -- the DBA Dash repository's read: every reason it stored from the driver, whole, by its own prefix (no pattern),
    -- as the shipping file's two statements
    IF c.tab = 'dbadash_repositories' THEN
      UPDATE pgvigil.dbadash_repositories SET reason = words WHERE left(reason, 5) = 'dsn: ';
      UPDATE pgvigil.dbadash_repositories SET reason = connect_words WHERE left(reason, 9) = 'connect: ';
    END IF;
    FOR i IN 1 .. coalesce(array_length(names, 1), 0) LOOP
      EXECUTE format('ALTER TABLE pgvigil.%I ENABLE %s TRIGGER %I', c.tab,
                     CASE states[i] WHEN 'A' THEN 'ALWAYS' WHEN 'R' THEN 'REPLICA' ELSE '' END, names[i]);
    END LOOP;
  END LOOP;
END $$;
