-- 자금 예약 발췌·축소 독립 예제
-- 발췌: 제품 internal/store/sql/w05_claim.sql·w06_claim.sql의 구획 잔액 조건부 갱신과
--       예약 키 중복 차감 방지 경계.
-- 축소 경계: 실제 capital_bucket·capital_claim·order_intent 연계, 전체 DDL, 금액 정밀도
--           규칙과 잠금 순서는 생략했다. 단일 계좌·단일 구획의 합성 잔액으로 조건부 갱신,
--           버전 확인, 잔액 부족 거절, 같은 예약 키 재요청 시 중복 차감 방지만 재현한다.
-- 실행: 격리 PostgreSQL에서 이 파일 전체를 실행한다. 마지막 ROLLBACK으로 합성 데이터를 남기지 않는다.
BEGIN;

CREATE TEMP TABLE capital_bucket (
  account_id text NOT NULL,
  bucket_no int NOT NULL,
  available_amount numeric(28,8) NOT NULL CHECK (available_amount >= 0),
  reserved_amount numeric(28,8) NOT NULL CHECK (reserved_amount >= 0),
  version bigint NOT NULL,
  PRIMARY KEY (account_id, bucket_no)
) ON COMMIT DROP;

INSERT INTO capital_bucket
  (account_id, bucket_no, available_amount, reserved_amount, version) VALUES
  ('acc-1', 0, 100.00000000, 0.00000000, 1);

CREATE TEMP TABLE reservation_ledger (
  reservation_key text PRIMARY KEY,
  account_id text NOT NULL,
  bucket_no int NOT NULL,
  amount numeric(28,8) NOT NULL CHECK (amount > 0)
) ON COMMIT DROP;

-- 요청을 순번대로 적용한다. 조건부 UPDATE와 예약 INSERT 구문은 한 번만 두고,
-- 요청값과 기대 결과는 VALUES 표로 모아 읽는다.
-- expected_applied가 참이면 예약 원장에 새 행이 생겨야 하고, 거짓이면 중복 키·
-- 오래된 버전·잔액 부족 중 하나로 갱신과 기록이 모두 일어나지 않아야 한다.
DO $$
DECLARE
  req record;
  applied_rows integer;
BEGIN
  FOR req IN
    SELECT seq, case_name, reservation_key, amount, expected_version, expected_applied
    FROM (VALUES
      (1, '정상 예약 1', 'reserve-1',     30.00000000, 1::bigint, true),
      (2, '중복 예약',   'reserve-1',     30.00000000, 2::bigint, false),
      (3, '오래된 버전', 'reserve-stale', 10.00000000, 1::bigint, false),
      (4, '정상 예약 2', 'reserve-2',     50.00000000, 2::bigint, true),
      (5, '잔액 부족',   'reserve-3',     30.00000000, 3::bigint, false),
      (6, '정상 예약 3', 'reserve-4',     20.00000000, 3::bigint, true)
    ) AS v(seq, case_name, reservation_key, amount, expected_version, expected_applied)
    ORDER BY seq
  LOOP
    WITH updated AS (
      UPDATE capital_bucket b
      SET available_amount = b.available_amount - req.amount,
          reserved_amount = b.reserved_amount + req.amount,
          version = b.version + 1
      WHERE b.account_id = 'acc-1'
        AND b.bucket_no = 0
        AND b.version = req.expected_version
        AND b.available_amount >= req.amount
        AND NOT EXISTS (
          SELECT 1 FROM reservation_ledger l
          WHERE l.reservation_key = req.reservation_key
        )
      RETURNING b.account_id, b.bucket_no
    )
    INSERT INTO reservation_ledger (reservation_key, account_id, bucket_no, amount)
    SELECT req.reservation_key, u.account_id, u.bucket_no, req.amount
    FROM updated u;

    GET DIAGNOSTICS applied_rows = ROW_COUNT;
    IF (applied_rows = 1) <> req.expected_applied THEN
      RAISE EXCEPTION '예약 요청 결과 불일치: seq=%, case=%, key=%, expected_applied=%, applied_rows=%',
        req.seq, req.case_name, req.reservation_key, req.expected_applied, applied_rows;
    END IF;
  END LOOP;
END $$;

CREATE TEMP TABLE reservation_expected (
  reservation_key text NOT NULL,
  account_id text NOT NULL,
  bucket_no int NOT NULL,
  amount numeric(28,8) NOT NULL
) ON COMMIT DROP;

INSERT INTO reservation_expected
  (reservation_key, account_id, bucket_no, amount) VALUES
  ('reserve-1', 'acc-1', 0, 30.00000000),
  ('reserve-2', 'acc-1', 0, 50.00000000),
  ('reserve-4', 'acc-1', 0, 20.00000000);

DO $$
DECLARE
  v_available numeric(28,8);
  v_reserved numeric(28,8);
  v_version bigint;
  v_actual_ledger bigint;
  v_expected_ledger bigint;
  v_diff bigint;
BEGIN
  SELECT available_amount, reserved_amount, version
  INTO v_available, v_reserved, v_version
  FROM capital_bucket
  WHERE account_id = 'acc-1' AND bucket_no = 0;

  IF v_available <> 0.00000000
     OR v_reserved <> 100.00000000
     OR v_version <> 4 THEN
    RAISE EXCEPTION '예약 잔액 불일치: available=%, reserved=%, version=%',
      v_available, v_reserved, v_version;
  END IF;

  SELECT count(*) INTO v_actual_ledger FROM reservation_ledger;
  SELECT count(*) INTO v_expected_ledger FROM reservation_expected;
  SELECT count(*) INTO v_diff
  FROM (
    (
      SELECT reservation_key, account_id, bucket_no, amount FROM reservation_ledger
      EXCEPT
      SELECT reservation_key, account_id, bucket_no, amount FROM reservation_expected
    )
    UNION ALL
    (
      SELECT reservation_key, account_id, bucket_no, amount FROM reservation_expected
      EXCEPT
      SELECT reservation_key, account_id, bucket_no, amount FROM reservation_ledger
    )
  ) AS d;

  IF v_actual_ledger <> v_expected_ledger OR v_diff <> 0 THEN
    RAISE EXCEPTION '예약 원장 불일치: actual=%, expected=%, diff=%',
      v_actual_ledger, v_expected_ledger, v_diff;
  END IF;
END $$;

ROLLBACK;
