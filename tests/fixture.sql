-- 격리 테스트용 축소 스키마. 각 사례에 필요한 열만 둔다.
CREATE TABLE wallet (
  address text PRIMARY KEY, version bigint DEFAULT 0, last_active_at timestamptz,
  history_request_generation bigint DEFAULT 2, history_completed_generation bigint DEFAULT 0,
  history_requested_at timestamptz DEFAULT now(), history_requested_coverage text,
  history_completed_at timestamptz, history_coverage_end_at timestamptz,
  tracked_refresh_date date, init_state text DEFAULT 'READY', observation_enabled boolean DEFAULT true
);
CREATE TABLE combo (
  address text REFERENCES wallet, coin text, direction text, score int,
  eligible boolean DEFAULT true, tracked boolean DEFAULT false, responsible boolean DEFAULT false,
  PRIMARY KEY(address, coin, direction)
);
INSERT INTO wallet(address,last_active_at) SELECT i::text, '2026-01-01' FROM generate_series(1,30) i;
INSERT INTO combo(address,coin,direction,score,tracked,responsible)
SELECT address, 'BTC', d, address::int, address='1', address='2'
FROM wallet CROSS JOIN (VALUES ('LONG'), ('SHORT')) t(d);
