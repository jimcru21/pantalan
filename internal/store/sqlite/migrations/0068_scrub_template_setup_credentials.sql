-- Old App-only Setups inserted the whole App batch before recording step 1.
UPDATE template_setups SET step = 1
WHERE step = 0 AND status != 'abandoned' AND json_type(CAST(plan AS TEXT), '$.Databases') IS NULL
  AND EXISTS (SELECT 1 FROM apps WHERE apps.id = json_extract(CAST(plan AS TEXT), '$.Apps[0].App.id'));

UPDATE template_setups SET plan = CAST(json_set(CAST(plan AS TEXT), '$.Apps', json((
    SELECT json_group_array(json_remove(value, '$.DomainEnv', '$.DatabaseEnv'))
    FROM json_each(CAST(template_setups.plan AS TEXT), '$.Apps')
))) AS BLOB)
WHERE step >= 1 OR status = 'abandoned';

UPDATE template_setups SET plan = CAST(json_set(CAST(plan AS TEXT), '$.Databases', json((
    SELECT json_group_array(json_remove(value, '$.Password', '$.RootPassword'))
    FROM json_each(CAST(template_setups.plan AS TEXT), '$.Databases')
))) AS BLOB)
WHERE (step >= 1 OR status = 'abandoned') AND json_type(CAST(plan AS TEXT), '$.Databases') = 'array';
