-- 코인별 저장이 모두 끝난 후에만 실행한다. 변경 행이 없으면 현재 상태를 다시 확인한다.
-- 인자 순서는 주소, 요청 세대, 완료 시각, 조회 종료, 일일 갱신 여부, 업무일, 예상 버전이다.
PREPARE complete_history(text, bigint, timestamptz, timestamptz, boolean, date, bigint) AS
WITH tracking AS (
  SELECT EXISTS (SELECT 1 FROM combo c WHERE c.address = $1 AND c.tracked = true) AS is_tracked
)
UPDATE wallet w
SET history_completed_generation = $2,
    history_completed_at = $3,
    history_coverage_end_at = $4::timestamptz,
    history_requested_at = CASE
      WHEN history_request_generation = $2 THEN NULL
      ELSE history_requested_at END,
    history_requested_coverage = CASE
      WHEN history_request_generation = $2 THEN NULL
      ELSE history_requested_coverage END,
    tracked_refresh_date = CASE
      WHEN $5 AND tracking.is_tracked
       AND history_request_generation = $2
       THEN GREATEST(tracked_refresh_date, $6::date) ELSE tracked_refresh_date END,
    version = version + 1
FROM tracking
WHERE w.address = $1 AND w.version = $7
  AND (w.init_state = 'READY' OR (w.observation_enabled = true AND NOT tracking.is_tracked))
  AND history_completed_generation < $2
  AND history_request_generation >= $2
  AND $4::timestamptz IS NOT NULL
  AND (history_coverage_end_at IS NULL
       OR $4::timestamptz >= history_coverage_end_at)
RETURNING address,
  history_completed_at::text AS history_completed_at,
  history_coverage_end_at::text AS history_coverage_end_at,
  history_requested_at::text AS history_requested_at,
  history_request_generation::text AS history_request_generation,
  history_completed_generation::text AS history_completed_generation,
  tracked_refresh_date::text AS tracked_refresh_date,
  version::text AS version;
