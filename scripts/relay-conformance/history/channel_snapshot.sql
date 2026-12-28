-- Use one snapshot for counts and rows on a read-only upgrade copy.
-- Keep disabled rows. Omit organization identifiers and credential data.
SELECT json_build_object(
    'version', 1,
    'platform', count(*) FILTER (WHERE owner_org_id = 0),
    'organization', count(*) FILTER (WHERE owner_org_id > 0),
    'rows', COALESCE(json_agg(json_build_object(
        'id', id,
        'scope', CASE WHEN owner_org_id = 0 THEN 'platform'
                      WHEN owner_org_id > 0 THEN 'organization' ELSE 'invalid' END,
        'provider', provider,
        'converter', converter
    ) ORDER BY id), '[]'::json)
)::text AS report
FROM channels;
