-- LAIAI v2: Align entity IDs with tkeapi conventions.
-- Pure single-statement SQL (compatible with cmd/migrate splitter, no dollar-quoting).
-- Note: gcd(7919, 10000000) = 1 and gcd(7919, 10000) = 1, guaranteeing collision-free bijective backfill.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS uid VARCHAR(32);

WITH numbered AS (
    SELECT id, ROW_NUMBER() OVER (ORDER BY id ASC) AS rn
    FROM users
    WHERE uid IS NULL OR uid = ''
)
UPDATE users u
SET uid = '100' || lpad((((n.rn * 7919) + 810834) % 10000000)::text, 7, '0')
FROM numbered n
WHERE u.id = n.id
  AND (u.uid IS NULL OR u.uid = '');

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_uid
    ON users (uid)
    WHERE uid IS NOT NULL AND uid <> '';

ALTER TABLE redemption_codes
    ADD COLUMN IF NOT EXISTS activity_id VARCHAR(16) NOT NULL DEFAULT '';

WITH grp AS (
    SELECT name, ROW_NUMBER() OVER (ORDER BY name ASC) AS rn
    FROM (
        SELECT DISTINCT name
        FROM redemption_codes
        WHERE activity_id = ''
    ) d
)
UPDATE redemption_codes r
SET activity_id = lpad((((g.rn * 7919) + 4123) % 10000)::text, 4, '0')
FROM grp g
WHERE r.name = g.name
  AND r.activity_id = '';

CREATE INDEX IF NOT EXISTS idx_redemption_codes_activity_id
    ON redemption_codes (activity_id);
