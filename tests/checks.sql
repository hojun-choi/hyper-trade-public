DO $$ BEGIN
  ASSERT (SELECT count(*) FROM selected) = 54;
  ASSERT (SELECT count(*) FROM selected WHERE place <= 25) = 50;
  ASSERT NOT EXISTS(SELECT FROM selected WHERE address IN ('3','4','5'));
END $$;

BEGIN;
EXECUTE lock_activity('[{"address":"2"},{"address":"1"}]');
EXECUTE save_activity('[{"address":"1","event_at":"2026-01-02","expected_version":0},
                        {"address":"2","event_at":"2026-01-01","expected_version":0}]');
COMMIT;
DO $$ BEGIN
  ASSERT (SELECT version FROM wallet WHERE address='1') = 1;
  ASSERT (SELECT version FROM wallet WHERE address='2') = 0;
END $$;

-- 1세대 처리 중 2세대가 이미 요청됐다.
EXECUTE complete_history('1',1,now(),'2026-02-01',true,'2026-02-01',1);
EXECUTE complete_history('1',1,now(),'2026-02-01',true,'2026-02-01',2);
EXECUTE complete_history('1',2,now(),'2026-01-31',true,'2026-02-02',2);
EXECUTE complete_history('1',2,now(),'2026-02-02',true,'2026-02-02',1);
DO $$ BEGIN
  ASSERT (SELECT version=2 AND history_requested_at IS NOT NULL AND history_completed_generation=1
    AND tracked_refresh_date IS NULL FROM wallet WHERE address='1');
END $$;
EXECUTE complete_history('1',2,now(),'2026-02-02',true,'2026-02-02',2);
DO $$ BEGIN
  ASSERT (SELECT version=3 AND history_completed_generation=2 AND history_requested_at IS NULL
    AND tracked_refresh_date='2026-02-02' FROM wallet WHERE address='1');
END $$;
