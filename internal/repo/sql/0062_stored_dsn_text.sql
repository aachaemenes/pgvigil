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
-- rewrites, from the driver's opening to the text's end, every server's line at the connect whose SQLSTATE is not
-- one of five whose words name only the string's user, database or the client's host, or the server's state: 28P01
-- (a wrong password), 28000 (a refused sign-in or host rule), 3D000 (a database that does not exist), 53300 (too many
-- connections), 57P03 (a server starting up or shutting down). It is decided by the code alone: the store holds no
-- string to compare, and no setting's check in PostgreSQL's own tree, 13 to 18, raises one of the five (a module's own
-- check is not covered for a text already stored). A refusal outside a connect (a query's own SET) has no server's
-- line and is kept, a later one on the same line as a kept connect error too: the arm reads a server's line to its
-- first SQLSTATE. A setting's value given in single quotes can hold '(SQLSTATE ' and a kept code; such a value from a
-- password's tail is read as that kept code and stays (it takes a quote and that text in the password).
--
-- A SQL Server string in the key=value or ODBC form whose password held a ';' written as it is was read as more keys
-- after that ';' (the DBA Dash repository's read): a port there moved the dial, and the SQL Server driver's dial text
-- names the host and that port ('unable to open tcp connection with host '<host>:<port>''); an authenticator there
-- that the driver does not have was named back ('provider <name> not found'). A seventh arm rewrites the dial text
-- from its opening to the text's end - every such text, since its port cannot be told apart from one a password's
-- tail gave, so a host that did not resolve or did not answer loses its name and port with it - and an eighth the
-- authenticator's words, from the ': ' before 'provider ' (or the text's start) to the text's end, the ': ' kept; it
-- reads the name across line breaks, since a bare ODBC value runs to the next ';'. The one cap on a stored text here,
-- the 500 bytes the DBA Dash read kept of a reason, cut a name of more than about 470 bytes before its ' not found';
-- that column is replaced whole (below), and the other four hold the text as the run wrote it, with no cap.
--
-- The same tail could give any key - a user, a database, an instance name, a 'host name in certificate', a value the
-- driver refuses - and the driver's or the server's text then repeated it, in more forms than any list of arms holds.
-- So every reason the DBA Dash repository's read stored from the driver is replaced whole, by the read's own prefix
-- and not by the driver's words: that read put 'dsn: ' before the driver's parse error and 'connect: ' before its
-- open error (the same at v0.3.0 and v0.3.1) and stored nothing after either but that error. A reason that opens
-- 'dsn: ' becomes the parse words; one that opens 'connect: ' one fixed sentence. Its other reasons - no driver text,
-- or a query's error after a connect that opened - are kept byte for byte; the reasons this version's read writes
-- open with neither prefix.
--
-- Each arm is a statement of its own a table, in the order below, so a later arm reads what an earlier one left;
-- each statement tests its arm's own literal opening before its pattern, so a row without it is not read by the
-- pattern.
--
-- The arms' literals hold backslashes ('\(', '\1') read as written only under standard_conforming_strings on: the
-- file sets it for its own transaction, so a database or a role that sets it off reads them the same.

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
    -- after 'server error: ' too the text holds no other error's opening: two errors on one line are never read as one;
    -- the sixth arm reads the server's line to its first SQLSTATE alone, so a kept code is never read past into a
    -- later error on the same line (a query's own, which has no opening)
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
  -- the words; the eighth's opens with '\1', the ': ' (or nothing, at the text's start) its cut matched, put back
  arm_words constant text[] := ARRAY[
    'a connection to a database named with an ''@'' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an ''@'' or a ''/'' written as it is, that name could hold a part of the password)',
    'a connection to a host named with an ''@'' failed (the rest of this text was removed at the upgrade because, from a URL whose password held an ''@'' written as it is, that name held a part of the password)',
    'a host name did not resolve (the rest of this text, the name with it, was removed at the upgrade because, from a URL written with an ''@'' in a query value, that name could hold a part of the password)',
    'a connection with a user name holding a ''?'' failed (the rest of this text was removed at the upgrade because, from a URL with no port whose query value held an ''@'' written as it is, that name could hold a part of the password)',
    'a connection string that read as a URL but did not open with the postgres or postgresql scheme in lower case was sent to the server as a setting''s name and refused (the rest of this text was removed at the upgrade because that name held the string''s password)',
    'the server refused the sign-in, the connection or a setting named in the connection string at the connect (the rest of this text was removed at the upgrade because a server''s words at the connect can repeat a part of the connection string, and a part of a password written in the keyword=value form could stand in a setting''s name or value; the server''s own log holds its line)',
    'a connection to a SQL Server did not open (the rest of this text, the host and the port with it, was removed at the upgrade because, from a connection string whose password held a '';'' written as it is, that port could be a part of the password)',
    '\1a connection to a SQL Server named an authenticator the driver does not have (the rest of this text was removed at the upgrade because, from a connection string whose password held a '';'' written as it is, that name could be a part of the password)'];
  -- each arm's literal opening, the text every match of its pattern holds: 'failed to connect to `' (arms 1 and 4
  -- open with it), 'lookup ' (arm 2), 'hostname resolving error' (arm 3), 'server error: ' (arms 5 and 6),
  -- 'unable to open tcp connection with host ''' (arm 7), 'provider ' (arm 8); the parse message's are
  -- 'cannot parse `' and 'unexpected ', in the parse statement itself
  arm_open constant text[] := ARRAY[
    'failed to connect to `',
    'lookup ',
    'hostname resolving error',
    'failed to connect to `',
    'server error: ',
    'server error: ',
    'unable to open tcp connection with host ''',
    'provider '];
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
    EXECUTE format('UPDATE pgvigil.%1$I SET %2$I = regexp_replace(%2$I, $1 || ''.*$'', $2)'
                   ' WHERE (strpos(%2$I, ''cannot parse `'') > 0 OR strpos(%2$I, ''unexpected '') > 0) AND %2$I ~ $1', c.tab, c.col)
      USING mark, words;
    FOR a IN 1 .. array_length(arm_where, 1) LOOP
      EXECUTE format('UPDATE pgvigil.%1$I SET %2$I = regexp_replace(%2$I, $2 || ''.*$'', $3)'
                     ' WHERE strpos(%2$I, $4) > 0 AND %2$I ~ $1', c.tab, c.col)
        USING arm_where[a], arm_cut[a], arm_words[a], arm_open[a];
    END LOOP;
    -- the DBA Dash repository's read: every reason it stored from the driver, whole, by its own prefix (no pattern)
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
