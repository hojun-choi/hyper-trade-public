package recovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Checkpoint는 재생이 어디까지 반영되었는지 기록한 축소 상태다.
// 제품의 DB 워터마크와 적용 원장 대신 파일 하나에 순번·합계·사건 내용을 저장한다.
type Checkpoint struct {
	AppliedSeq int64            `json:"appliedSeq"`
	Total      int64            `json:"total"`
	Seen       map[string]Event `json:"seen"`
}

// Snapshot은 현재 재생 상태의 요약이다.
type Snapshot struct {
	AppliedSeq int64
	Total      int64
	Seen       int
}

// Recovery는 저널과 체크포인트를 묶어 사건을 순번대로 재생한다.
type Recovery struct {
	mu             sync.Mutex
	journal        *Journal
	checkpointPath string
	checkpoint     Checkpoint
}

// Open은 저널을 검증하고 마지막 체크포인트를 읽는다.
func Open(dir string) (*Recovery, error) {
	journal, err := OpenJournal(dir)
	if err != nil {
		return nil, err
	}
	checkpointPath := filepath.Join(dir, checkpointFile)
	checkpoint, err := loadCheckpoint(checkpointPath)
	if err != nil {
		return nil, err
	}
	records := journal.Records()
	var lastSeq int64
	if len(records) > 0 {
		lastSeq = records[len(records)-1].Seq
	}
	if checkpoint.AppliedSeq > lastSeq {
		return nil, fmt.Errorf("%w: 적용 순번 %d가 저널 마지막 순번 %d보다 큽니다",
			ErrCheckpoint, checkpoint.AppliedSeq, lastSeq)
	}
	return &Recovery{journal: journal, checkpointPath: checkpointPath, checkpoint: checkpoint}, nil
}

func loadCheckpoint(path string) (Checkpoint, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Checkpoint{Seen: make(map[string]Event)}, nil
	}
	if err != nil {
		return Checkpoint{}, fmt.Errorf("recovery: 체크포인트 읽기: %w", err)
	}
	var checkpoint Checkpoint
	if err := json.Unmarshal(raw, &checkpoint); err != nil {
		return Checkpoint{}, fmt.Errorf("%w: 체크포인트 손상: %v", ErrCheckpoint, err)
	}
	if checkpoint.AppliedSeq < 0 {
		return Checkpoint{}, fmt.Errorf("%w: 적용 순번이 음수입니다", ErrCheckpoint)
	}
	if checkpoint.Seen == nil {
		checkpoint.Seen = make(map[string]Event)
	}
	if checkpoint.AppliedSeq > 0 && len(checkpoint.Seen) == 0 {
		return Checkpoint{}, fmt.Errorf("%w: 적용 순번은 있는데 반영한 사건이 없습니다", ErrCheckpoint)
	}
	for id, event := range checkpoint.Seen {
		if id != event.ID || event.validate() != nil {
			return Checkpoint{}, fmt.Errorf("%w: 체크포인트 사건 %q가 올바르지 않습니다", ErrCheckpoint, id)
		}
	}
	return checkpoint, nil
}

// Append는 저널에 새 사건을 추가한다.
func (r *Recovery) Append(event Event) (Record, error) {
	return r.journal.Append(event)
}

// Snapshot은 현재 체크포인트의 요약을 복사해 돌려준다.
func (r *Recovery) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Snapshot{
		AppliedSeq: r.checkpoint.AppliedSeq,
		Total:      r.checkpoint.Total,
		Seen:       len(r.checkpoint.Seen),
	}
}

// Replay는 체크포인트 다음 순번부터 저널 기록을 재생한다.
//
// apply는 체크포인트 커밋 전에 호출되는 축소된 적용 경계다. apply가 오류를 돌려주면
// 체크포인트를 저장하지 않고 그 순번에서 멈추므로, 다시 호출하면 같은 순번부터 재시도한다.
// 같은 사건 식별자가 같은 내용으로 이미 반영되어 있으면 apply를 호출하지 않고 순번만
// 전진한다. 같은 식별자에 다른 내용이 오면 ErrConflict로 멈추고 상태를 바꾸지 않는다.
func (r *Recovery) Replay(apply func(Event) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, record := range r.journal.Records() {
		if record.Seq <= r.checkpoint.AppliedSeq {
			continue
		}
		if err := r.replayRecord(record, apply); err != nil {
			return err
		}
	}
	return nil
}

func (r *Recovery) replayRecord(record Record, apply func(Event) error) error {
	next := Checkpoint{
		AppliedSeq: record.Seq,
		Total:      r.checkpoint.Total,
		Seen:       make(map[string]Event, len(r.checkpoint.Seen)+1),
	}
	for id, event := range r.checkpoint.Seen {
		next.Seen[id] = event
	}

	if previous, ok := r.checkpoint.Seen[record.Event.ID]; ok {
		if previous != record.Event {
			return fmt.Errorf("%w: 사건 %s의 기존 내용과 다릅니다", ErrConflict, record.Event.ID)
		}
		// 같은 사건의 재수신은 원장에 다시 더하지 않고 순번만 전진한다.
	} else {
		if apply != nil {
			if err := apply(record.Event); err != nil {
				return fmt.Errorf("recovery: %d번 사건 적용 실패: %w", record.Seq, err)
			}
		}
		next.Total += record.Event.Delta
		next.Seen[record.Event.ID] = record.Event
	}

	if err := saveCheckpoint(r.checkpointPath, next); err != nil {
		return err
	}
	r.checkpoint = next
	return nil
}

func saveCheckpoint(path string, checkpoint Checkpoint) error {
	data, err := json.Marshal(checkpoint)
	if err != nil {
		return fmt.Errorf("recovery: 체크포인트 직렬화: %w", err)
	}
	tmpPath := path + ".tmp"
	file, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("recovery: 체크포인트 임시 파일 생성: %w", err)
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("recovery: 체크포인트 쓰기: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("recovery: 체크포인트 동기화: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("recovery: 체크포인트 닫기: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("recovery: 체크포인트 교체: %w", err)
	}
	renamed = true
	if err := syncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("recovery: 체크포인트 디렉터리 동기화: %w", err)
	}
	return nil
}
