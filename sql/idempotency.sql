-- 멱등 처리 발췌·축소 독립 예제
-- 발췌: 제품의 Delta 이벤트 중복 검사에서 같은 (kind, event_key)의 동일 사건은 한 번만 반영하고,
--       같은 키의 수량·주문·payload가 다르면 모순으로 거절하며 기존 기록을 바꾸지 않는 경계.
-- 축소 경계: 실제 Delta 장부, HAMT 인덱스, payload 직렬화·해시와 복구 연동은 생략했다.
--           payload_digest는 미리 계산된 합성 식별자이며 실제 해시 산식이 아니다.
-- 실행: 격리 PostgreSQL에서 이 파일 전체를 실행한다. 마지막 ROLLBACK으로 합성 데이터를 남기지 않는다.
BEGIN;

CREATE TEMP TABLE delta_event (
  kind text NOT NULL,
  event_key text NOT NULL,
  order_id text,
  change_qty numeric(28,8) NOT NULL,
  payload_digest text NOT NULL,
  PRIMARY KEY (kind, event_key)
) ON COMMIT DROP;

CREATE TEMP TABLE incoming_event (
  seq int PRIMARY KEY,
  kind text NOT NULL,
  event_key text NOT NULL,
  order_id text,
  change_qty numeric(28,8) NOT NULL,
  payload_digest text NOT NULL
) ON COMMIT DROP;

INSERT INTO incoming_event
  (seq, kind, event_key, order_id, change_qty, payload_digest) VALUES
  (1, 'FILL', 'evt-1', 'order-1', 10.00000000, 'payload-a'),
  (2, 'FILL', 'evt-1', 'order-1', 10.00000000, 'payload-a'),
  (3, 'FILL', 'evt-1', 'order-1', 12.00000000, 'payload-a'),
  (4, 'FILL', 'evt-2', 'order-2',  5.00000000, 'payload-b'),
  (5, 'FILL', 'evt-1', 'order-1', 10.00000000, 'payload-a');

CREATE TEMP TABLE processing_result (
  seq int PRIMARY KEY,
  kind text NOT NULL,
  event_key text NOT NULL,
  outcome text NOT NULL
) ON COMMIT DROP;

-- 사건을 순서대로 적용한다.
-- 새 키는 APPLIED, 같은 키·같은 내용은 DUPLICATE, 같은 키·다른 내용은 CONFLICT로 남기며
-- DUPLICATE·CONFLICT 모두 기존 장부 행을 추가하거나 수정하지 않는다.
DO $$
DECLARE
  item incoming_event%ROWTYPE;
  stored delta_event%ROWTYPE;
  inserted_rows integer;
  outcome text;
BEGIN
  FOR item IN SELECT * FROM incoming_event ORDER BY seq LOOP
    INSERT INTO delta_event (kind, event_key, order_id, change_qty, payload_digest)
    VALUES (item.kind, item.event_key, item.order_id, item.change_qty, item.payload_digest)
    ON CONFLICT (kind, event_key) DO NOTHING;
    GET DIAGNOSTICS inserted_rows = ROW_COUNT;

    IF inserted_rows = 1 THEN
      outcome := 'APPLIED';
    ELSE
      SELECT * INTO stored
      FROM delta_event
      WHERE kind = item.kind AND event_key = item.event_key;

      IF stored.order_id IS NOT DISTINCT FROM item.order_id
         AND stored.change_qty = item.change_qty
         AND stored.payload_digest = item.payload_digest THEN
        outcome := 'DUPLICATE';
      ELSE
        outcome := 'CONFLICT';
      END IF;
    END IF;

    INSERT INTO processing_result (seq, kind, event_key, outcome)
    VALUES (item.seq, item.kind, item.event_key, outcome);
  END LOOP;
END $$;

CREATE TEMP TABLE expected_result (
  seq int NOT NULL,
  kind text NOT NULL,
  event_key text NOT NULL,
  outcome text NOT NULL
) ON COMMIT DROP;

INSERT INTO expected_result (seq, kind, event_key, outcome) VALUES
  (1, 'FILL', 'evt-1', 'APPLIED'),
  (2, 'FILL', 'evt-1', 'DUPLICATE'),
  (3, 'FILL', 'evt-1', 'CONFLICT'),
  (4, 'FILL', 'evt-2', 'APPLIED'),
  (5, 'FILL', 'evt-1', 'DUPLICATE');

DO $$
DECLARE
  v_events bigint;
  v_original_qty numeric(28,8);
  v_actual_result bigint;
  v_expected_result bigint;
  v_diff bigint;
BEGIN
  SELECT count(*) INTO v_events FROM delta_event;
  SELECT change_qty INTO v_original_qty
  FROM delta_event
  WHERE kind = 'FILL' AND event_key = 'evt-1';

  IF v_events <> 2 OR v_original_qty <> 10.00000000 THEN
    RAISE EXCEPTION '멱등 장부 불일치: events=%, evt-1 change_qty=%',
      v_events, v_original_qty;
  END IF;

  SELECT count(*) INTO v_actual_result FROM processing_result;
  SELECT count(*) INTO v_expected_result FROM expected_result;
  SELECT count(*) INTO v_diff
  FROM (
    (
      SELECT seq, kind, event_key, outcome FROM processing_result
      EXCEPT
      SELECT seq, kind, event_key, outcome FROM expected_result
    )
    UNION ALL
    (
      SELECT seq, kind, event_key, outcome FROM expected_result
      EXCEPT
      SELECT seq, kind, event_key, outcome FROM processing_result
    )
  ) AS d;

  IF v_actual_result <> v_expected_result OR v_diff <> 0 THEN
    RAISE EXCEPTION '멱등 판정 불일치: actual=%, expected=%, diff=%',
      v_actual_result, v_expected_result, v_diff;
  END IF;
END $$;

ROLLBACK;
