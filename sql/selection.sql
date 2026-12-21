-- 선정 발췌·축소 독립 예제
-- 발췌: 제품 internal/store/sql/q12_candidates.sql의 풀별 row_number 순위와
--       기존 관리 대상(tracked 또는 진행 중 책임) 합집합 판단.
-- 축소 경계: 실제 점수 산식(수익률 합·최악값·초기 수량 비율), 적격성 필터,
--           전체 스키마·인덱스·세션 커서 연동은 제외했다. 아래 score는 공개하지 않는
--           산식을 미리 계산했다고 가정한 가상 값이며, 풀별 상위 후보 수는 25 대신 2로 줄였다.
-- 실행: 격리 PostgreSQL에서 이 파일 전체를 실행한다. 마지막 ROLLBACK으로 합성 데이터를 남기지 않는다.
BEGIN;

CREATE TEMP TABLE pool_candidate (
  address text NOT NULL,
  coin text NOT NULL,
  direction text NOT NULL,
  score numeric NOT NULL
) ON COMMIT DROP;

INSERT INTO pool_candidate (address, coin, direction, score) VALUES
  ('addr-01', 'BTC', 'LONG',  90),
  ('addr-02', 'BTC', 'LONG',  70),
  ('addr-03', 'BTC', 'LONG',  50),
  ('addr-04', 'BTC', 'LONG',  50),
  ('addr-05', 'BTC', 'SHORT', 80),
  ('addr-06', 'BTC', 'SHORT', 60),
  ('addr-07', 'ETH', 'LONG', 100),
  ('addr-08', 'ETH', 'LONG',  30),
  ('addr-09', 'ETH', 'LONG',  20);

CREATE TEMP TABLE managed_position (
  address text NOT NULL,
  coin text NOT NULL,
  direction text NOT NULL,
  tracked boolean NOT NULL,
  responsibility_ended_at timestamptz,
  PRIMARY KEY (address, coin, direction)
) ON COMMIT DROP;

INSERT INTO managed_position
  (address, coin, direction, tracked, responsibility_ended_at) VALUES
  ('addr-03', 'BTC', 'LONG',  true,  '2026-12-20T00:00:00Z'),
  ('addr-08', 'ETH', 'LONG',  true,  NULL),
  ('addr-10', 'SOL', 'LONG',  false, NULL),
  ('addr-11', 'SOL', 'LONG',  true,  '2026-12-20T00:00:00Z'),
  ('addr-12', 'XRP', 'SHORT', false, '2026-12-20T00:00:00Z');

-- 풀별 상위 2개 후보와 기존 관리 대상을 합집합으로 고른다.
-- addr-03은 후보 3순위지만 tracked 관리 대상이라 포함된다.
-- addr-10·addr-11은 후보 행이 없어도 관리 대상이므로 포함된다.
CREATE TEMP TABLE selection_result ON COMMIT DROP AS
WITH ranked AS (
  SELECT
    address, coin, direction, score,
    row_number() OVER (
      PARTITION BY coin, direction
      ORDER BY score DESC, address COLLATE "C"
    ) AS pool_rank
  FROM pool_candidate
),
top_pool AS (
  SELECT address, coin, direction
  FROM ranked
  WHERE pool_rank <= 2
),
managed AS (
  SELECT address, coin, direction
  FROM managed_position
  WHERE tracked OR responsibility_ended_at IS NULL
),
selected_keys AS (
  SELECT address, coin, direction FROM top_pool
  UNION
  SELECT address, coin, direction FROM managed
)
SELECT
  k.address,
  k.coin,
  k.direction,
  r.score,
  r.pool_rank,
  (r.pool_rank IS NOT NULL AND r.pool_rank <= 2) AS from_pool,
  (m.address IS NOT NULL) AS from_managed
FROM selected_keys k
LEFT JOIN ranked r USING (address, coin, direction)
LEFT JOIN managed m USING (address, coin, direction);

CREATE TEMP TABLE selection_expected (
  address text NOT NULL,
  coin text NOT NULL,
  direction text NOT NULL,
  score numeric,
  pool_rank bigint,
  from_pool boolean NOT NULL,
  from_managed boolean NOT NULL
) ON COMMIT DROP;

INSERT INTO selection_expected
  (address, coin, direction, score, pool_rank, from_pool, from_managed) VALUES
  ('addr-01', 'BTC', 'LONG',  90,   1,    true,  false),
  ('addr-02', 'BTC', 'LONG',  70,   2,    true,  false),
  ('addr-03', 'BTC', 'LONG',  50,   3,    false, true),
  ('addr-05', 'BTC', 'SHORT', 80,   1,    true,  false),
  ('addr-06', 'BTC', 'SHORT', 60,   2,    true,  false),
  ('addr-07', 'ETH', 'LONG', 100,   1,    true,  false),
  ('addr-08', 'ETH', 'LONG',  30,   2,    true,  true),
  ('addr-10', 'SOL', 'LONG',  NULL, NULL, false, true),
  ('addr-11', 'SOL', 'LONG',  NULL, NULL, false, true);

DO $$
DECLARE
  actual_rows bigint;
  expected_rows bigint;
  diff_rows bigint;
BEGIN
  SELECT count(*) INTO actual_rows FROM selection_result;
  SELECT count(*) INTO expected_rows FROM selection_expected;
  SELECT count(*) INTO diff_rows
  FROM (
    (
      SELECT address, coin, direction, score, pool_rank, from_pool, from_managed
      FROM selection_result
      EXCEPT
      SELECT address, coin, direction, score, pool_rank, from_pool, from_managed
      FROM selection_expected
    )
    UNION ALL
    (
      SELECT address, coin, direction, score, pool_rank, from_pool, from_managed
      FROM selection_expected
      EXCEPT
      SELECT address, coin, direction, score, pool_rank, from_pool, from_managed
      FROM selection_result
    )
  ) AS d;

  IF actual_rows <> expected_rows OR diff_rows <> 0 THEN
    RAISE EXCEPTION '선정 결과 불일치: actual=%, expected=%, diff=%',
      actual_rows, expected_rows, diff_rows;
  END IF;
END $$;

ROLLBACK;
