-- 0765: secret_keys_masked, the record of one more pass over the stored text.
--
-- libpq takes scram_client_key and scram_server_key from PostgreSQL 18: a role signs in with them in place of its password.
-- Every release before this one stored a connection string's value of them as written, and a record that says the password
-- pass is done (passwords_masked) says nothing of them. migrate reads the texts that name one of them, or libpq's
-- oauth_client_secret, once more for every instance, one no configuration file names too, since it needs none of an
-- instance's settings (collect.SecretKeysPass), and records it here. run, collect and serve wait for that record as they
-- wait for the password pass's.
ALTER TABLE pgvigil.instance_text_settings ADD COLUMN IF NOT EXISTS secret_keys_masked boolean NOT NULL DEFAULT false;

-- import_text_settings is 0062's with this file's pass beside the password pass: an instance whose record does not say it
-- is refused, and a record this function makes says it where the instance was first seen after this file was applied,
-- since nothing older is stored for it.
CREATE OR REPLACE FUNCTION pgvigil.import_text_settings(p_want jsonb)
RETURNS TABLE (instance_name text, owed text) LANGUAGE plpgsql AS $$
DECLARE
  w record;
  v_id int;
  v_first timestamptz;
  v_qt text;
  v_ms text;
  v_pm boolean;
  v_sk boolean;
  v_cut timestamptz := coalesce((SELECT v.applied_at FROM pgvigil.schema_version v WHERE v.version = '0062_rewrite_stored_text.sql'),
                                '-infinity');
  v_keys timestamptz := coalesce((SELECT v.applied_at FROM pgvigil.schema_version v WHERE v.version = '0765_secret_keys.sql'),
                                 'infinity');
BEGIN
  FOR w IN SELECT e->>'name' AS n, e->>'query_text' AS qt, e->>'mask_settings' AS ms
             FROM jsonb_array_elements(coalesce(p_want, '[]'::jsonb)) e LOOP
    v_id := NULL;
    SELECT i.instance_id, i.first_seen INTO v_id, v_first FROM pgvigil.instances i WHERE i.name = w.n;
    CONTINUE WHEN v_id IS NULL; -- not stored yet: nothing of it to rewrite
    IF w.qt = 'normalized' AND EXISTS (SELECT 1 FROM pgvigil.plans p WHERE p.instance_id = v_id AND p.format = 'text') THEN
      instance_name := w.n;
      owed := 'it holds a text-format plan, which query_text normalized does not keep (migrate removes it; stop the service before migrate)';
      RETURN NEXT;
      CONTINUE;
    END IF;
    v_qt := NULL;
    v_ms := NULL;
    v_pm := NULL;
    v_sk := NULL;
    SELECT s.query_text, s.mask_settings, s.passwords_masked, s.secret_keys_masked INTO v_qt, v_ms, v_pm, v_sk
      FROM pgvigil.instance_text_settings s WHERE s.instance_id = v_id;
    IF v_qt IS NULL THEN
      IF v_first <= v_cut THEN
        instance_name := w.n;
        owed := 'its stored text has not been rewritten since the upgrade';
        RETURN NEXT;
        CONTINUE;
      END IF;
      v_sk := v_first > v_keys;
      INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by, passwords_masked, secret_keys_masked)
      VALUES (v_id, w.qt, w.ms, 'collector', true, v_sk) ON CONFLICT (instance_id) DO NOTHING;
      v_qt := w.qt;
      v_ms := w.ms;
      v_pm := true;
    END IF;
    IF NOT v_pm THEN
      instance_name := w.n;
      owed := 'its stored text has not had its password pass since the upgrade';
      RETURN NEXT;
    ELSIF NOT v_sk THEN
      instance_name := w.n;
      owed := 'its stored text has not had its pass for SCRAM keys since the upgrade';
      RETURN NEXT;
    ELSIF v_qt IS DISTINCT FROM w.qt OR v_ms IS DISTINCT FROM w.ms THEN
      instance_name := w.n;
      owed := format('its stored text is under query_text %s and mask_settings %s, and the file now says query_text %s and mask_settings %s',
                     v_qt, v_ms, w.qt, w.ms);
      RETURN NEXT;
    END IF;
  END LOOP;
END $$;
