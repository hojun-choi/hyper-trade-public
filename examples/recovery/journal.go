package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	recordPrefix   = "record-"
	recordSuffix   = ".json"
	checkpointFile = "checkpoint.json"
)

var (
	// ErrInvalidEvent는 사건 필수 필드가 빠졌거나 잘못된 경우다.
	ErrInvalidEvent = errors.New("recovery: 잘못된 사건")
	// ErrCorrupt는 저널 기록 파일의 이름·JSON·순번·내용이 손상된 경우다.
	ErrCorrupt = errors.New("recovery: 손상된 저널 기록")
	// ErrSequenceGap은 1번부터 이어진 저널 순번 중 빠진 기록이 있는 경우다.
	ErrSequenceGap = errors.New("recovery: 저널 순번 단절")
	// ErrConflict는 같은 사건 식별자에 다른 내용이 다시 들어온 경우다.
	ErrConflict = errors.New("recovery: 같은 사건 식별자의 내용이 모순됨")
	// ErrCheckpoint는 체크포인트 파일이나 순번 관계가 올바르지 않은 경우다.
	ErrCheckpoint = errors.New("recovery: 체크포인트 오류")
)

// Event는 축소 저널이 기록하는 원장 사건 한 건이다.
// Delta는 정수 증감이며 양수·음수를 모두 허용한다.
type Event struct {
	ID    string `json:"id"`
	Delta int64  `json:"delta"`
}

func (e Event) validate() error {
	if e.ID == "" || strings.ContainsAny(e.ID, "\x00\r\n") {
		return fmt.Errorf("%w: 사건 식별자가 비었거나 제어 문자를 포함합니다", ErrInvalidEvent)
	}
	if e.Delta == 0 {
		return fmt.Errorf("%w: 사건 증감이 0입니다", ErrInvalidEvent)
	}
	return nil
}

// Record는 저널의 한 순번에 기록된 사건이다.
type Record struct {
	Seq   int64 `json:"seq"`
	Event Event `json:"event"`
}

func recordFileName(seq int64) string {
	return fmt.Sprintf("%s%020d%s", recordPrefix, seq, recordSuffix)
}

// Journal은 디렉터리의 기록 파일과 메모리의 순번 상태를 묶는다.
type Journal struct {
	mu      sync.Mutex
	dir     string
	nextSeq int64
	records []Record
}

// OpenJournal은 디렉터리의 기록 파일을 순번대로 검사하고 다음 순번을 준비한다.
// 기록 파일 이름과 내용 순번이 다르거나 JSON·사건 내용이 손상되면 ErrCorrupt를,
// 1번부터 이어진 순번 중 빠진 기록이 있으면 ErrSequenceGap을 돌려준다.
func OpenJournal(dir string) (*Journal, error) {
	if dir == "" {
		return nil, errors.New("recovery: 저널 디렉터리가 비었습니다")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("recovery: 저널 디렉터리 준비: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("recovery: 저널 디렉터리 읽기: %w", err)
	}

	bySeq := make(map[int64]Record)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, recordPrefix) || !strings.HasSuffix(name, recordSuffix) {
			continue
		}
		suffix := strings.TrimSuffix(strings.TrimPrefix(name, recordPrefix), recordSuffix)
		seq, parseErr := strconv.ParseInt(suffix, 10, 64)
		if parseErr != nil || seq <= 0 || recordFileName(seq) != name {
			return nil, fmt.Errorf("%w: 잘못된 기록 파일 이름 %q", ErrCorrupt, name)
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			return nil, fmt.Errorf("recovery: 저널 기록 읽기: %w", readErr)
		}
		record, decodeErr := decodeRecord(raw)
		if decodeErr != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, name, decodeErr)
		}
		if record.Seq != seq {
			return nil, fmt.Errorf("%w: 파일 순번 %d와 기록 순번 %d가 다릅니다", ErrCorrupt, seq, record.Seq)
		}
		if validateErr := record.Event.validate(); validateErr != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, name, validateErr)
		}
		bySeq[seq] = record
	}

	records := make([]Record, 0, len(bySeq))
	for seq := int64(1); seq <= int64(len(bySeq)); seq++ {
		record, ok := bySeq[seq]
		if !ok {
			return nil, fmt.Errorf("%w: %d번 기록이 없습니다", ErrSequenceGap, seq)
		}
		records = append(records, record)
	}
	return &Journal{dir: dir, nextSeq: int64(len(records)) + 1, records: records}, nil
}

func decodeRecord(raw []byte) (Record, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record Record
	if err := decoder.Decode(&record); err != nil {
		return Record{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Record{}, errors.New("기록 뒤에 추가 데이터가 있습니다")
		}
		return Record{}, err
	}
	return record, nil
}

// Append는 다음 순번을 배정해 기록 파일을 하나 만들고 파일과 디렉터리를 동기화한다.
// 기존 파일을 덮어쓰지 않으며, 쓰기 실패 시 만들던 파일을 정리한다.
func (j *Journal) Append(event Event) (Record, error) {
	if err := event.validate(); err != nil {
		return Record{}, err
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	seq := j.nextSeq
	record := Record{Seq: seq, Event: event}
	data, err := json.Marshal(record)
	if err != nil {
		return Record{}, fmt.Errorf("recovery: 저널 기록 직렬화: %w", err)
	}
	path := filepath.Join(j.dir, recordFileName(seq))
	if err := writeFileSync(path, data); err != nil {
		return Record{}, err
	}
	j.records = append(j.records, record)
	j.nextSeq++
	return record, nil
}

// Records는 현재 저널 기록을 순번 순서대로 복사해 돌려준다.
func (j *Journal) Records() []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Record, len(j.records))
	copy(out, j.records)
	return out
}

func writeFileSync(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("recovery: 저널 기록 생성: %w", err)
	}
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
		if !committed {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("recovery: 저널 기록 쓰기: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("recovery: 저널 기록 동기화: %w", err)
	}
	if err := file.Close(); err != nil {
		closed = true
		return fmt.Errorf("recovery: 저널 기록 닫기: %w", err)
	}
	closed = true
	if err := syncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("recovery: 저널 디렉터리 동기화: %w", err)
	}
	committed = true
	return nil
}

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer handle.Close()
	return handle.Sync()
}
