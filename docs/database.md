# 데이터 모델과 트랜잭션

[시스템 구조](architecture.md) · [자금 예약](capital-management.md) · [장애 복구](recovery.md)

한 지갑이 BTC 롱을 닫고 곧바로 다시 열었다. 뒤늦게 첫 거래의 매도 체결이 도착했다면 주소와 코인만으로 어느 잔고를 줄여야 할지 알 수 없다. 통계를 묶는 단위와 실제 주문을 연결하는 단위를 나눈 이유다.

![거래 주기를 중심으로 본 논리적 데이터 관계](../assets/diagrams/erd.svg)

## 거래 주기와 주문의 관계

| 기록 | 구분 기준 | 막아야 할 오류 |
|---|---|---|
| 지갑 성과 `combo` | 지갑 주소·코인·방향 | BTC 롱과 숏의 성과를 한 순위로 집계 |
| 관리 거래 `copy_cycle` | 실행 계좌·거래 주기 | 이전 거래나 기존 보유 자산까지 매도 |
| 주문 `order_intent` | 거래 주기·개별 주문 ID | 취소된 주문을 다음 주문으로 덮어쓰기 |
| 거래소 체결 | 계좌·주문·체결 식별자 | 소켓과 REST에서 받은 체결을 이중 반영 |

최초 매수, 추가 매수 두 번, 전량 매도까지 `copy_cycle`은 하나다. `order_intent`는 적어도 네 건이다. 한 주문이 만료돼 남은 수량을 다시 주문하면 기존 주문을 닫고 새 주문을 기록한다.

## 원천 수량과 계좌 자금

`copy_delta_event`에는 아직 주문에 쓰지 않은 원천 코인 수량의 변화를 기록한다. `capital_claim`에는 각 주문이 어느 자금 구획에서 얼마를 확보했는지 남긴다. 한쪽은 원천 코인 수량, 다른 쪽은 계좌의 기준 통화다.

부분 체결로 1만 원을 덜 썼다고 Delta에 1만을 더할 수는 없다. 해당 주문에 배정한 원천 수량 중 [미체결 비율에 해당하는 몫](delta-ledger.md#미체결분을-되돌리는-기준)만 돌려놓는다.

## 중복과 모순의 구분

장부는 한 거래 안에서 사건 종류와 키를 조합해 이미 반영한 기록을 찾는다. 거래소 시각만 쓰면 같은 밀리초의 서로 다른 체결이 겹친다. 아래는 서버의 중복 판정 부분이다.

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

[SQL 예제](../sql/idempotency.sql)에서 `evt-1`의 최초 수량은 10이다. 같은 키로 10이 다시 오면 중복, 12가 오면 모순이다. 두 경우 모두 원본은 10으로 남지만 후자는 원인을 확인해야 한다. `ON CONFLICT DO NOTHING`만 쓰면 이 차이가 사라진다.

## 트랜잭션이 끝나는 지점

실시간 서버는 메모리에서 수량과 자금을 함께 예약한다. 아래 SQL은 같은 자금을 두 번 쓸 수 없는 조건을 별도로 재현하는 예제다. 주문마다 DB 쓰기가 끝나길 기다린다는 의미는 아니다.

[예약 SQL](../sql/reservation.sql)은 잔액과 버전을 확인한 뒤 갱신에 성공한 행만 `RETURNING`으로 넘겨 예약 기록을 만든다. 거래소 응답을 기다리는 동안에는 DB 트랜잭션을 열어 두지 않는다. 요청을 보낸 후에는 DB를 롤백해도 거래소의 주문이 취소되지 않기 때문이다. 그 시점부터는 [주문 ID 조회](order-execution.md)와 [저널 재생](recovery.md)이 필요하다.

표시값과 판단값도 구분한다. 화면에서 원화는 정수, USDT는 소수 두 자리까지 표시하지만 그 값을 다음 계산에 넣지 않는다. 표시 수량이 0이어도 실제 잔량이 없다거나 관리 책임이 끝났다는 뜻은 아니다.
