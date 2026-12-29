# 데이터 모델과 트랜잭션 경계

[시스템 구조](architecture.md) · [슬롯별 자금 예약](capital-management.md) · [장애 복구](recovery.md)

**지갑 성과를 집계하는 단위(`combo`)와 실제 계좌 주문을 관리하는 단위(`copy_cycle`)를 분리했다.** 한 지갑이 BTC 롱을 닫고 곧바로 다시 열었을 때 첫 거래의 매도 체결이 뒤늦게 도착해도, 주소와 코인만으로 합산하지 않고 거래 주기별로 격리해 이전 거래와 새 거래가 섞이지 않게 막는다.

![거래 주기(copy_cycle)를 중심으로 본 논리적 데이터 모델](../assets/diagrams/erd.svg)

## 핵심 엔티티와 보호하는 오류

| 테이블 | 구분 기준 | 차단하는 사고 |
| :--- | :--- | :--- |
| **지갑 성과 `combo`** | 지갑 주소 · 코인 · 방향 | BTC 롱과 숏 성과를 하나의 순위로 혼합 집계 |
| **관리 거래 `copy_cycle`** | 실행 계좌 · 거래 주기 | 이전 거래나 진입 전 개인 보유 자산까지 매도 |
| **개별 주문 `order_intent`** | 거래 주기 · Client Order ID | 취소·만료된 주문을 재주문으로 덮어쓰기 |
| **거래소 체결** | 계좌 · 주문 · 체결 ID | WS와 REST에서 받은 동일 체결 이중 반영 |

최초 매수, 추가 매수 2회, 전량 매도까지 하나의 `copy_cycle`로 묶이며, 그 아래에 최소 4건의 `order_intent`가 매달린다. 주문이 만료돼 잔여 수량을 다시 내보낼 때도 기존 주문을 덮어쓰지 않고 닫은 뒤 새 주문 행을 만든다.

## 원천 코인 수량(`copy_delta_event`)과 계좌 자금(`capital_claim`)의 분리

- **`copy_delta_event`:** 아직 내 주문에 쓰지 않은 **원천 코인 수량(Delta)**의 변화를 기록한다.
- **`capital_claim`:** 각 주문이 어느 슬롯·여유금에서 **계좌 기준 통화(KRW/USDT)**를 얼마 예약·사용했는지 기록한다.

두 테이블의 단위가 다르기 때문에, 부분 체결로 1만 원을 덜 썼다고 Delta에 1만을 더할 수 없다. 해당 주문에 배정한 원천 수량 중 [미체결 비율에 해당하는 몫](delta-ledger.md#미체결-반환과-사후-체결-정정)만 정확히 되돌린다.

## 중복(무시)과 모순(거절)의 구분

장부는 한 거래 안에서 `사건 종류 + 이벤트 키` 조합으로 이미 반영한 기록을 판별한다. 거래소 시각만 쓰면 같은 밀리초의 서로 다른 체결이 겹치기 때문이다.

```go
eventMapKey := kind + "\x00" + key
if prev != nil && prev.events != nil {
    if record, ok := deltaHamtGet(prev.events, eventMapKey); ok {
        conflict, err := deltaDuplicateConflict(record, kind, key, orderID, changeText, basePayload)
        if err != nil {
            return nil, nil, err
        }
        if conflict {
            return nil, nil, fmt.Errorf("tradecache: 같은 키의 Delta 이벤트가 모순됩니다: %s %s", kind, key)
        }
        return b, nil, nil
    }
}
```

[중복 처리 SQL 예제](../sql/idempotency.sql)에서 `evt-1`의 최초 수량이 `10`일 때, 같은 키로 `10`이 다시 오면 **중복(무시)**, `12`가 오면 **모순(거절)**으로 처리한다. `ON CONFLICT DO NOTHING`만 쓰면 데이터 오염 신호인 모순까지 조용히 묻히기 때문이다.

## DB 트랜잭션을 끝내는 경계

- **실시간 경로:** 원천 체결은 메모리 캐시에 즉시 합산하고(원천 체크포인트는 최신값 비동기 DB 병합), 주문 예약·체결 확정·종료·복구·정산 시점에만 미기록 체결을 묶어 로컬 저널에 1회 일괄 기록한 뒤 PostgreSQL은 비동기 백업한다.
- **외부 API 호출 중 트랜잭션 금지:** 거래소 주문 API 응답을 기다리는 동안에는 DB 트랜잭션을 열어 두지 않는다. 요청이 이미 네트워크를 떠난 뒤에는 DB를 롤백해도 거래소 주문이 취소되지 않기 때문이다. 그 시점부터의 정합성은 [동일 주문 ID 조회](order-execution.md)와 [저널 재생](recovery.md)이 책임진다.
- **표시값과 판단값 분리:** 콘솔 화면에서 원화는 정수, USDT는 소수 둘째 자리로 표시하지만 계산에는 절대 쓰지 않는다. 화면에 `0`으로 보여도 실제 소액 잔량이 남아 있다면 [최종 정산 규칙](order-execution.md#거래소-스펙-차이에-따른-최종-정산)에 따라 정확히 판별한다.

```sh
make sql
```

[자금 예약 SQL](../sql/reservation.sql) · [중복·모순 SQL](../sql/idempotency.sql) · [후보 선정 SQL](../sql/selection.sql)
