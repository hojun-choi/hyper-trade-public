package recovery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func TestJournalOrderGapAndCorruption(t *testing.T) {
	dir := t.TempDir()
	journal, err := OpenJournal(dir)
	if err != nil {
		t.Fatalf("저널 열기 오류: %v", err)
	}
	events := []Event{
		{ID: "event-a", Delta: 10},
		{ID: "event-b", Delta: -3},
		{ID: "event-c", Delta: 5},
	}
	for index, event := range events {
		record, appendErr := journal.Append(event)
		if appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
		if record.Seq != int64(index+1) || record.Event != event {
			t.Fatalf("기록=%+v, want seq=%d event=%+v", record, index+1, event)
		}
	}

	reopened, err := OpenJournal(dir)
	if err != nil {
		t.Fatalf("재열기 오류: %v", err)
	}
	records := reopened.Records()
	if len(records) != len(events) {
		t.Fatalf("기록 수=%d, want %d", len(records), len(events))
	}
	for index, record := range records {
		if record.Seq != int64(index+1) || record.Event != events[index] {
			t.Fatalf("%d번째 기록=%+v, want %+v", index, record, events[index])
		}
	}

	t.Run("순번 누락", func(t *testing.T) {
		gapDir := t.TempDir()
		gapJournal, openErr := OpenJournal(gapDir)
		if openErr != nil {
			t.Fatalf("저널 열기 오류: %v", openErr)
		}
		for _, event := range events {
			if _, appendErr := gapJournal.Append(event); appendErr != nil {
				t.Fatalf("기록 추가 오류: %v", appendErr)
			}
		}
		if removeErr := os.Remove(filepath.Join(gapDir, recordFileName(2))); removeErr != nil {
			t.Fatalf("기록 삭제 오류: %v", removeErr)
		}
		if _, openErr := OpenJournal(gapDir); !errors.Is(openErr, ErrSequenceGap) {
			t.Fatalf("순번 누락 오류=(%v), want ErrSequenceGap", openErr)
		}
	})

	t.Run("손상된 JSON", func(t *testing.T) {
		corruptDir := t.TempDir()
		corruptJournal, openErr := OpenJournal(corruptDir)
		if openErr != nil {
			t.Fatalf("저널 열기 오류: %v", openErr)
		}
		if _, appendErr := corruptJournal.Append(events[0]); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
		corruptPath := filepath.Join(corruptDir, recordFileName(1))
		if writeErr := os.WriteFile(corruptPath, []byte(`{"seq":1,"event":`), 0o600); writeErr != nil {
			t.Fatalf("손상 파일 작성 오류: %v", writeErr)
		}
		if _, openErr := OpenJournal(corruptDir); !errors.Is(openErr, ErrCorrupt) {
			t.Fatalf("손상 JSON 오류=(%v), want ErrCorrupt", openErr)
		}
	})

	t.Run("파일 순번과 내용 순번 불일치", func(t *testing.T) {
		mismatchDir := t.TempDir()
		mismatchJournal, openErr := OpenJournal(mismatchDir)
		if openErr != nil {
			t.Fatalf("저널 열기 오류: %v", openErr)
		}
		if _, appendErr := mismatchJournal.Append(events[0]); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
		mismatchPath := filepath.Join(mismatchDir, recordFileName(1))
		if writeErr := os.WriteFile(mismatchPath,
			[]byte(`{"seq":2,"event":{"id":"event-a","delta":10}}`), 0o600); writeErr != nil {
			t.Fatalf("순번 불일치 파일 작성 오류: %v", writeErr)
		}
		if _, openErr := OpenJournal(mismatchDir); !errors.Is(openErr, ErrCorrupt) {
			t.Fatalf("순번 불일치 오류=(%v), want ErrCorrupt", openErr)
		}
	})
}

func TestReplayIdempotentDuplicateAndConflict(t *testing.T) {
	dir := t.TempDir()
	recovery, err := Open(dir)
	if err != nil {
		t.Fatalf("복구 열기 오류: %v", err)
	}
	events := []Event{
		{ID: "event-a", Delta: 10},
		{ID: "event-b", Delta: -3},
		{ID: "event-a", Delta: 10},
		{ID: "event-c", Delta: 5},
	}
	for _, event := range events {
		if _, appendErr := recovery.Append(event); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
	}

	var applied []string
	if replayErr := recovery.Replay(func(event Event) error {
		applied = append(applied, event.ID)
		return nil
	}); replayErr != nil {
		t.Fatalf("재생 오류: %v", replayErr)
	}
	if !equalStrings(applied, []string{"event-a", "event-b", "event-c"}) {
		t.Fatalf("적용된 사건=%v, want event-a, event-b, event-c", applied)
	}
	snapshot := recovery.Snapshot()
	if snapshot.AppliedSeq != 4 || snapshot.Total != 12 || snapshot.Seen != 3 {
		t.Fatalf("재생 뒤 상태=%+v, want seq=4 total=12 seen=3", snapshot)
	}

	if _, appendErr := recovery.Append(Event{ID: "event-a", Delta: 99}); appendErr != nil {
		t.Fatalf("모순 기록 추가 오류: %v", appendErr)
	}
	if replayErr := recovery.Replay(func(Event) error {
		t.Fatal("모순 사건이 적용 콜백을 호출했습니다")
		return nil
	}); !errors.Is(replayErr, ErrConflict) {
		t.Fatalf("모순 재생 오류=(%v), want ErrConflict", replayErr)
	}
	if got := recovery.Snapshot(); got != snapshot {
		t.Fatalf("모순 사건이 상태를 바꿨습니다: %+v -> %+v", snapshot, got)
	}
}

func TestReplayStopsAtMidFailureAndResumes(t *testing.T) {
	dir := t.TempDir()
	recovery, err := Open(dir)
	if err != nil {
		t.Fatalf("복구 열기 오류: %v", err)
	}
	for _, event := range []Event{
		{ID: "event-a", Delta: 5},
		{ID: "event-b", Delta: 7},
		{ID: "event-c", Delta: -2},
	} {
		if _, appendErr := recovery.Append(event); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
	}

	injected := errors.New("주입된 중간 실패")
	var calls []string
	replayErr := recovery.Replay(func(event Event) error {
		calls = append(calls, event.ID)
		if event.ID == "event-b" {
			return injected
		}
		return nil
	})
	if !errors.Is(replayErr, injected) {
		t.Fatalf("중간 실패 오류=(%v), want 주입 오류", replayErr)
	}
	if !equalStrings(calls, []string{"event-a", "event-b"}) {
		t.Fatalf("실패 전 적용 콜백=%v", calls)
	}
	snapshot := recovery.Snapshot()
	if snapshot.AppliedSeq != 1 || snapshot.Total != 5 || snapshot.Seen != 1 {
		t.Fatalf("중간 실패 뒤 상태=%+v, want seq=1 total=5 seen=1", snapshot)
	}

	// 재시작한 복구기는 체크포인트 다음 순번부터 다시 재생한다.
	restarted, err := Open(dir)
	if err != nil {
		t.Fatalf("재시작 복구 열기 오류: %v", err)
	}
	var resumed []string
	if replayErr := restarted.Replay(func(event Event) error {
		resumed = append(resumed, event.ID)
		return nil
	}); replayErr != nil {
		t.Fatalf("재시도 재생 오류: %v", replayErr)
	}
	if !equalStrings(resumed, []string{"event-b", "event-c"}) {
		t.Fatalf("재시도 적용 사건=%v, want event-b, event-c", resumed)
	}
	snapshot = restarted.Snapshot()
	if snapshot.AppliedSeq != 3 || snapshot.Total != 10 || snapshot.Seen != 3 {
		t.Fatalf("재시도 뒤 상태=%+v, want seq=3 total=10 seen=3", snapshot)
	}
}

func TestRestartDoesNotDoubleApply(t *testing.T) {
	dir := t.TempDir()
	recovery, err := Open(dir)
	if err != nil {
		t.Fatalf("복구 열기 오류: %v", err)
	}
	for _, event := range []Event{
		{ID: "event-a", Delta: 10},
		{ID: "event-b", Delta: 20},
	} {
		if _, appendErr := recovery.Append(event); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
	}
	var firstCalls []string
	if replayErr := recovery.Replay(func(event Event) error {
		firstCalls = append(firstCalls, event.ID)
		return nil
	}); replayErr != nil {
		t.Fatalf("첫 재생 오류: %v", replayErr)
	}
	if !equalStrings(firstCalls, []string{"event-a", "event-b"}) {
		t.Fatalf("첫 재생 적용 사건=%v", firstCalls)
	}

	restarted, err := Open(dir)
	if err != nil {
		t.Fatalf("재시작 복구 열기 오류: %v", err)
	}
	replayed := 0
	if replayErr := restarted.Replay(func(Event) error {
		replayed++
		return nil
	}); replayErr != nil {
		t.Fatalf("재시작 뒤 재생 오류: %v", replayErr)
	}
	if replayed != 0 {
		t.Fatalf("재시작 뒤 이미 반영한 사건을 다시 적용했습니다: %d", replayed)
	}
	snapshot := restarted.Snapshot()
	if snapshot.AppliedSeq != 2 || snapshot.Total != 30 || snapshot.Seen != 2 {
		t.Fatalf("재시작 뒤 상태=%+v, want seq=2 total=30 seen=2", snapshot)
	}

	// 같은 사건이 새 순번으로 한 번 더 기록되어도 재시작 뒤 중복 반영하지 않는다.
	if _, appendErr := restarted.Append(Event{ID: "event-a", Delta: 10}); appendErr != nil {
		t.Fatalf("중복 기록 추가 오류: %v", appendErr)
	}
	if _, appendErr := restarted.Append(Event{ID: "event-c", Delta: 5}); appendErr != nil {
		t.Fatalf("새 기록 추가 오류: %v", appendErr)
	}
	var nextCalls []string
	if replayErr := restarted.Replay(func(event Event) error {
		nextCalls = append(nextCalls, event.ID)
		return nil
	}); replayErr != nil {
		t.Fatalf("추가 재생 오류: %v", replayErr)
	}
	if !equalStrings(nextCalls, []string{"event-c"}) {
		t.Fatalf("추가 재생 적용 사건=%v, want event-c", nextCalls)
	}
	snapshot = restarted.Snapshot()
	if snapshot.AppliedSeq != 4 || snapshot.Total != 35 || snapshot.Seen != 3 {
		t.Fatalf("추가 재생 뒤 상태=%+v, want seq=4 total=35 seen=3", snapshot)
	}

	final, err := Open(dir)
	if err != nil {
		t.Fatalf("최종 재시작 복구 열기 오류: %v", err)
	}
	replayed = 0
	if replayErr := final.Replay(func(Event) error {
		replayed++
		return nil
	}); replayErr != nil {
		t.Fatalf("최종 재생 오류: %v", replayErr)
	}
	if replayed != 0 {
		t.Fatalf("최종 재시작 뒤 중복 적용=%d", replayed)
	}
	if got := final.Snapshot(); got != snapshot {
		t.Fatalf("최종 상태=%+v, want %+v", got, snapshot)
	}
}

func TestOpenRejectsCorruptCheckpoint(t *testing.T) {
	dir := t.TempDir()
	recovery, err := Open(dir)
	if err != nil {
		t.Fatalf("복구 열기 오류: %v", err)
	}
	if _, appendErr := recovery.Append(Event{ID: "event-a", Delta: 1}); appendErr != nil {
		t.Fatalf("기록 추가 오류: %v", appendErr)
	}
	if writeErr := os.WriteFile(filepath.Join(dir, checkpointFile), []byte("{"), 0o600); writeErr != nil {
		t.Fatalf("손상 체크포인트 작성 오류: %v", writeErr)
	}
	if _, openErr := Open(dir); !errors.Is(openErr, ErrCheckpoint) {
		t.Fatalf("손상 체크포인트 오류=(%v), want ErrCheckpoint", openErr)
	}
}

func TestReplayApplySuccessBeforeCheckpointSaveFailure(t *testing.T) {
	dir := t.TempDir()
	recovery, err := Open(dir)
	if err != nil {
		t.Fatalf("복구 열기 오류: %v", err)
	}
	for _, event := range []Event{
		{ID: "event-a", Delta: 10},
		{ID: "event-b", Delta: 5},
	} {
		if _, appendErr := recovery.Append(event); appendErr != nil {
			t.Fatalf("기록 추가 오류: %v", appendErr)
		}
	}

	// 체크포인트 임시 파일 자리를 비어 있지 않은 디렉터리로 막아 저장만 실패시킨다.
	blocker := filepath.Join(dir, checkpointFile+".tmp")
	if mkdirErr := os.Mkdir(blocker, 0o700); mkdirErr != nil {
		t.Fatalf("체크포인트 차단 디렉터리 생성 오류: %v", mkdirErr)
	}
	if writeErr := os.WriteFile(filepath.Join(blocker, "block"), []byte("x"), 0o600); writeErr != nil {
		t.Fatalf("체크포인트 차단 파일 작성 오류: %v", writeErr)
	}

	var firstCalls []string
	replayErr := recovery.Replay(func(event Event) error {
		firstCalls = append(firstCalls, event.ID)
		return nil
	})
	if replayErr == nil {
		t.Fatal("체크포인트 저장 실패가 전달되지 않았습니다")
	}
	// event-a 적용은 성공했지만 체크포인트는 저장되지 않아 1번부터 남아 있다.
	if !equalStrings(firstCalls, []string{"event-a"}) {
		t.Fatalf("체크포인트 저장 실패 전 적용 사건=%v, want event-a", firstCalls)
	}
	if snapshot := recovery.Snapshot(); snapshot.AppliedSeq != 0 || snapshot.Total != 0 || snapshot.Seen != 0 {
		t.Fatalf("저장 실패 뒤 상태=%+v, want seq=0 total=0 seen=0", snapshot)
	}

	if removeErr := os.RemoveAll(blocker); removeErr != nil {
		t.Fatalf("체크포인트 차단 디렉터리 제거 오류: %v", removeErr)
	}
	restarted, err := Open(dir)
	if err != nil {
		t.Fatalf("중단 뒤 재시작 복구 열기 오류: %v", err)
	}
	if snapshot := restarted.Snapshot(); snapshot.AppliedSeq != 0 || snapshot.Total != 0 || snapshot.Seen != 0 {
		t.Fatalf("재시작 상태=%+v, want seq=0 total=0 seen=0", snapshot)
	}

	var secondCalls []string
	if replayErr := restarted.Replay(func(event Event) error {
		secondCalls = append(secondCalls, event.ID)
		return nil
	}); replayErr != nil {
		t.Fatalf("재시도 재생 오류: %v", replayErr)
	}
	// 경계: 적용 성공 뒤 체크포인트 저장 전 중단이면 같은 사건이 다음 실행에서 다시 호출된다.
	if !equalStrings(secondCalls, []string{"event-a", "event-b"}) {
		t.Fatalf("재시도 적용 사건=%v, want event-a, event-b", secondCalls)
	}
	if snapshot := restarted.Snapshot(); snapshot.AppliedSeq != 2 || snapshot.Total != 15 || snapshot.Seen != 2 {
		t.Fatalf("재시도 뒤 상태=%+v, want seq=2 total=15 seen=2", snapshot)
	}
}
