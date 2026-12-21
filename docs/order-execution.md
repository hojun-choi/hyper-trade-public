# 주문 상태와 체결 대조

[시스템 구조](architecture.md) · [자금 예약](capital-management.md) · [재시작 복구](recovery.md)

서버가 주문을 보낸 직후 연결이 끊겼다. 거래소에 요청이 도착하지 않은 경우와 이미 주문을 접수했지만 응답만 사라진 경우가 같은 오류로 보인다. 후자에서 새 ID로 재시도하면 같은 주문이 두 번 나간다.

![송신 전 거절, 응답 유실, 접수 확인에 따른 처리](../assets/diagrams/order-lifecycle.svg)

## 전송과 조회

[주문 예제](../examples/execution/executor.go)는 거래소에서 필요한 동작을 두 개로 줄였다.

```go
type Venue interface {
    Place(ctx context.Context, req Request) (PlaceResponse, error)
    Lookup(ctx context.Context, clientOrderID string) (LookupResult, error)
}
```

`Submit`은 전송 전에 요청 ID와 내용을 묶는다. 같은 ID와 같은 내용이면 기존 결과를 반환한다. 수량이 다르면 요청이 충돌한 것으로 보고 거절한다. 거래소 호출에 앞서 이 검사를 마쳐야 동시에 들어온 두 요청이 모두 전송되는 일을 막을 수 있다.

| 확인한 사실 | 다음 동작 | 원천 수량 예약 |
|---|---|---|
| 로컬에서 송신 전 거절 | 미전송 처리 | 복원한 뒤 다음 판단 허용 |
| 보냈지만 응답 유실 | `UNKNOWN` 유지, 같은 ID로 조회 | 결과를 확인할 때까지 유지 |
| 주문 존재 확인 | 거래소의 주문 상태와 체결 내역 대조 | 미결분 유지 |
| 일부만 체결한 뒤 정상 종결 | 미체결량 확정 | 쓰지 않은 몫만 반환 |

`Resolve`에서 조회가 실패하거나 아직 주문을 찾지 못해도 명시적 거절로 처리하지 않는다. 반대로 `CONFIRMED`는 주문의 존재를 확인했다는 뜻이다. 전량 체결은 별도로 확인한다.

## 주문 하나에 체결이 여러 건일 때

수량 10인 주문에서 체결 3과 4가 역순으로 도착했다. 늦게 받은 3을 오래된 기록이라 버리면 보유량은 4다. REST에서 4를 다시 읽고 한 번 더 더하면 11이 된다. 실제 체결량은 7이다.

[체결 예제](../examples/execution/fills.go)는 시각이 앞선 별도 체결을 수용하고, 같은 체결의 재전송은 한 번만 반영한다. 이후 미결 주문을 취소해도 돌려줄 수량은 10이 아니라 3이다. [Delta 장부](delta-ledger.md)에서는 이 3을 주문에 배정한 원천 수량으로 환산한다.

## 포지션 종료와 손익 확정

원천이 포지션을 닫아도 내 매도 주문은 아직 미결일 수 있다. 내 보유량이 0이 된 뒤에도 수수료나 잔여 자산의 귀속을 확인해야 할 수 있다. 따라서 완료 목록에는 관리 책임이 끝난 거래를 표시하고, 평균 수익률에는 비용 정산까지 확정한 거래만 넣는다.

```sh
go test -v ./examples/execution -run 'TestConcurrentDuplicate|TestLostResponse|TestResolve|TestFillLedger'
```

[전송 테스트](../examples/execution/executor_test.go)는 모의 거래소가 요청을 받은 뒤 응답을 잃게 하고 `Place` 호출 횟수와 `Lookup` 결과를 확인한다. [체결 테스트](../examples/execution/fills_test.go)는 도착 순서와 중복을 바꿔 최종 수량을 대조한다. 프로세스가 끝나 메모리까지 사라진 경우는 [재생 예제](../examples/recovery/recovery.go)에서 다룬다.
