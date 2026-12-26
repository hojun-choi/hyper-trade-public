# 주문 상태와 체결 대조

[시스템 구조](architecture.md) · [자금 예약](capital-management.md) · [재시작 복구](recovery.md)

**우리 주문의 최종 체결 정본은 거래소 REST다.** WebSocket(WS) 체결은 포지션에만 먼저 반영하고, 자금 예약 해소와 미체결 Delta 반환은 주문별 직렬 REST 확인으로 한 번만 확정한다. 응답이 유실된 주문은 재전송하지 않고 동일 주문 ID로 조회하되, 그 주문이 새 Delta 주문을 막지 않도록 몫과 예약을 분리한다.

![송신 전 거절, 응답 유실, 접수 확인에 따른 처리](../assets/diagrams/order-lifecycle.svg)

## 전송 멱등성과 응답 유실 처리

주문을 보낸 직후 연결이 끊기면 거래소 미도착과 응답 유실이 같은 오류로 보인다. 후자에서 새 ID로 재시도하면 중복 주문이 발생한다. [주문 예제](../examples/execution/executor.go)는 전송 전에 요청 ID와 내용을 먼저 고정한다.

```go
type Venue interface {
    Place(ctx context.Context, req Request) (PlaceResponse, error)
    Lookup(ctx context.Context, clientOrderID string) (LookupResult, error)
}
```

| 확인된 상태 | 처리 방식 | 주문 몫·자금 예약 |
|---|---|---|
| 송신 전 로컬 거절 | 미전송 확정 | 즉시 복원 |
| 송신 후 응답 유실 (`UNKNOWN`) | 재전송 금지, 동일 ID로 결과 조회 | 결과 확정 전까지 유지 (새 Delta 주문은 차단 안 함) |
| 주문 접수 확인 | 주문 상세·체결 REST 대조 | 미체결분 유지 |
| 부분 체결 후 종결 | REST 확정량 기준 정산 | 미체결 비율만 Delta로 단회 반환 |

**기존 주문이 `UNKNOWN`이나 미체결 상태여도 새 Delta 주문을 막지 않는다.** 앞 주문의 수량과 자금 예약만 격리한 채, 남은 가용 범위 안에서 다음 신호를 즉시 처리한다. 실제로 첫 주문 `0.1`의 결과가 불명인 상태에서 새 신호 `0.3`을 주입한 30회 시험 모두 기존 예약을 유지한 채 **30/30건 즉시 전송 진입(중앙값 0.602ms · p95 0.991ms)**을 확인했다. [실시간 처리 상세](realtime-processing.md)

## WS 잠정 반영과 REST 최종 확정

`100`을 예약한 매수 주문에서 WS로 `50` 체결을 먼저 관측했고, 이후 REST에서 `40` 체결 후 취소 종결이 확정됐다고 하자.

![WS와 REST 사이의 포지션, 예약액, 확정 사용액, 가용액](../assets/diagrams/confirmation.svg)

- **WS 단계:** 포지션에만 `50`을 잠정 반영한다. WS 체결액은 이미 예약한 `100`에 포함된 값이므로 **주문 예약은 `100`, 가용액은 `0`을 그대로 유지**하고 DB 저장이나 Delta 반환을 실행하지 않는다.
- **REST 확정 단계:** 포지션은 WS와의 차이(`adjustment = 40 − 50 = −10`)만큼 보정해 `40`으로 맞춘다. 확정 사용액 `40`, 예약 해소 `100 → 0`, 가용 반환 `60`, 미체결 Delta 반환 `+60`을 한 번에 처리한다.

| WS 잠정 체결 | REST 확정 체결 | 포지션 보정 (`adjustment`) | 확정 사용 / 가용 반환 | 반환 Delta | 동일 REST 재수신 시 추가 반환 |
|---:|---:|---:|---:|---:|---:|
| 50 | 40 | **−10** | 40 / 60 | **+60** | **0** |
| 30 | 40 | **+10** | 40 / 60 | **+60** | **0** |

두 경우를 각 5회씩 검증한 10회 모두 포지션·확정 사용 `40`, 예약 `0`, 가용 `60`, 중복 반환 `0`으로 일치했다. [집계 JSON](../benchmarks/results/order-path.json) · [체결 대조 예제](../examples/execution/confirmation.go) · [중복·역순 시험](../examples/execution/confirmation_test.go)

## 직렬 REST 확인과 정기 재조회 경합 제거

초기 구조에서는 주문 직후 REST 상세·체결 조회가 끝나기 전에 1초 주기 백그라운드 재조회가 같은 주문을 한 번 더 조회하는 경합이 있었다. 이를 **주문별 단일 직렬 경로**로 정리했다.

```text
주문 전송 → 주문 API 응답 → 거래소별 상세·체결 REST 직렬 조회 → 결과 반영
  ├─ 확정·종결 → 처리 완료 (정기 재조회 개입 없음)
  └─ 실패·불명·미종결 → 정기 재조회 대상으로 인계 (동일 주문 ID 유지)
```

최초 확인이 진행 중인 동안 정기 재조회는 해당 주문을 건너뛰고 다른 주문만 확인한다. 합성 시험에서 Coinone과 Binance 모두 최초 상세 조회 중복 호출이 **수정 전 2회 → 수정 후 1회**로 해소됐고, 최초 확인이 실패한 주문은 동일 ID로 정상 재개됐다.

## 다중 체결 역순·중복 방지와 손익 정산 분리

한 주문의 체결 `3`과 `4`가 역순으로 오거나 REST에서 같은 체결이 다시 조회돼도, [체결 원장 예제](../examples/execution/fills.go)는 체결 ID 기준으로 중복을 걸러내고 시각이 앞선 누락 체결을 수용해 정확한 누계(`7`)만 반영한다.

포지션이 `0`이 되어 운영이 종료된 뒤에도 수수료·펀딩비나 잔여 수량 원가가 미확인이면 손익 확정을 **정산 대기**로 분리한다. 실제 거래소 근거가 모두 갖춰진 거래만 완료 성과에 한 번 반영하며 KRW와 USDT 손익은 합산하지 않는다.

```sh
go test -v ./examples/execution -run 'TestConcurrentDuplicate|TestLostResponse|TestResolve|TestFillLedger|TestConfirm'
```

[전송 테스트](../examples/execution/executor_test.go) · [체결 테스트](../examples/execution/fills_test.go) · [재생 예제](../examples/recovery/recovery.go)
