-- 입력은 주소당 최신 이벤트 한 건이다. 두 문장은 한 트랜잭션에서 실행한다.
PREPARE lock_activity(jsonb) AS
SELECT w.address, w.last_active_at, w.version
FROM wallet w JOIN jsonb_to_recordset($1) AS i(address text) USING (address)
ORDER BY w.address COLLATE "C"
FOR NO KEY UPDATE OF w;

PREPARE save_activity(jsonb) AS
UPDATE wallet AS w
SET last_active_at = i.event_at,
    version = w.version + 1
FROM jsonb_to_recordset($1) AS i(address text, event_at timestamptz, expected_version bigint)
WHERE w.address = i.address
  AND w.version = i.expected_version
  AND w.last_active_at < i.event_at
RETURNING w.address, w.last_active_at::text AS last_active_at, w.version::text AS version;
