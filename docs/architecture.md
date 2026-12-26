# 시스템 구조와 단일 제어자

[Hyper-trade](../README.md) · [데이터 모델](database.md) · [운영 콘솔](console.md)

Hyper-trade는 공개 체결 스트림을 한 번만 수신해 **지갑 분석 경로**와 **계좌별 실시간 주문 경로**로 분리한다. 실시간 주문 판단은 캐시에서 처리하고, PostgreSQL에는 로컬 저널을 거쳐 비동기로 백업한다.

![공개 체결이 지갑 분석과 주문 실행으로 갈라지는 구조](../assets/diagrams/architecture.svg)

예를 들어 지갑 A와 B가 같은 시각에 BTC를 매수했을 때, Coinone 계좌가 이미 A의 BTC 거래를 추적 중이라면 B의 체결은 지갑 통계에만 반영하고 A의 주문 수량에는 섞지 않는다. Binance 계좌는 자체 거래 상태를 기준으로 독립적으로 판단한다.

## F1~F6 단일 제어자 리팩토링

**모든 실거래 업무 판단을 한 파일(`live_trade.go`)로 모으고, 하위 모듈에는 순수 실행 기능만 남겼다.**

초기 구현은 Go 단위 테스트 작성에 유리하도록 주문·체결·복구·종료 판단을 `dispatch`, `strategy`, `execution`, `reconcile`, `closing` 등 여러 패키지로 잘게 나눴다. 그러나 실제로 발생한 버그는 조각난 함수 내부가 아니라 **큰 업무 흐름 사이의 교차 분기**(복구 중 수동 종료, WS 잠정 체결 후 REST 정정, 미체결 주문 중 신규 신호 등)에 집중됐다.

- 파편화된 단위 테스트는 모두 통과해도, 실제 흐름에서는 하위 모듈에 숨은 차단 조건 때문에 주문이 막히거나 중복 처리됐다.
- 판단 코드가 여러 파일에 흩어져 있어 **사람이 읽을 때도, AI 에이전트가 코드를 수정할 때도 특정 분기를 놓치는 일**이 반복됐다.

리팩토링에서는 **진행·보류·재개·종료 판단권을 단일 제어자로 집중**하고, 거래소 통신·수량 산식·원자적 예약·영속 저장 같은 세부 구현만 모듈로 분리했다.

![파편화된 업무 판단을 F1~F6 단일 제어자로 통합한 리팩토링 구조](../assets/diagrams/single-controller.svg)

| 흐름 | 책임 | 핵심 원칙 |
| :--- | :--- | :--- |
| **F1 · 원천 수량 변화** | 추적 지갑 체결 수신·중복 제거·0 경계 분리 | 이번 체결은 바로 주문 입력에 쓰고, 계산 중 유입분만 Delta에 누적 |
| **F2 · 신규 거래 진입** | 선정 자격·슬롯·소유 충돌 확인, 초기 기준 기록 | Coinone은 진입 전 개인 보유량을 기록해 자동 거래 관리량만 분리 |
| **F3 · 주문·REST 확정** | Delta 합산 주문, WS 잠정 반영, 직렬 REST 확정 | 앞 주문이 미체결·결과 불명이어도 몫만 분리하고 새 Delta 주문 허용 |
| **F4 · 종료·최종 청산** | 원천 0·반전 및 수동 종료 최우선 처리 | 복구 중·거래소 OFF에도 목표 0을 유지하고 관리 수량 확인 즉시 청산 |
| **F5 · 공통 구간 복구** | 재시작·불일치·수동 복구를 양 거래소 단일 흐름으로 처리 | 저장값 일치 시 전체 조회 생략, 불일치 시 HL 시작 시각부터 대조 |
| **F6 · 캐시 기준 정산** | 체결·수수료·펀딩·잔량 근거 확인 후 손익 확정 | 운영 종료와 정산 확정을 분리, 근거 부족 시 정산 대기 유지 |

결과적으로 한 파일만 읽어도 "왜 이 주문이 나갔는지, 왜 보류됐는지, 왜 복구가 끝났는지"를 바로 추적할 수 있게 됐다. **사람과 AI 에이전트 모두 전체 분기를 일관되게 이해할 수 있어 가독성, 분기 단순화, 교차 버그 수정 속도가 함께 개선됐다.**

## 체결 한 건의 처리 순서

1. **수신** — Hyperliquid `trades` 스트림에서 체결을 읽는다. 새 주소는 이력 수집 대상으로 등록하고 추적 중인 주소의 포지션은 즉시 갱신한다.
2. **귀속** — 계좌별로 해당 코인을 관리하는 진행 거래를 찾는다. 첫 진입이면 선정 상태, 방향, 빈 슬롯, 기존 보유량 기준을 확인한다.
3. **계산** — 이번 체결 변화량에 기존 미처리 Delta를 더해 이번 주문 몫으로 분리한다. 계산 도중 들어온 체결은 별도 Delta에 누적한다.
4. **전송** — 원천 수량과 계좌 자금을 원자적으로 예약한다. 전송이 끝나면 응답을 기다리는 동안에도 다음 신호를 처리할 수 있다.
5. **확정** — 계좌 WebSocket 체결은 포지션에만 잠정 반영한다. 직렬 REST 확인으로 최종 체결량을 대조해 포지션 차액(`adjustment`)과 미체결 Delta 반환을 한 번에 확정한다.

## 서버 패키지와 공개 예제

공개 예제는 각 핵심 단계의 동작을 외부 의존성 없이 Go 표준 라이브러리만으로 검증할 수 있게 발췌·축소한 코드다.

| 서버의 `internal/` 패키지 | 공개 예제 | 검증하는 동작 | 상세 문서 |
| :--- | :--- | :--- | :--- |
| `hyperliquid` | [stream](../examples/stream/queue.go) | 수신 큐 삽입·소비, 이전 연결 이벤트 폐기 | [실시간 처리](realtime-processing.md) |
| `hyperliquid`, `source` | [scheduler](../examples/scheduler/gate.go) | 일반 이력과 우선 조회의 API 요청 예산 공유 | [지갑 발굴](wallet-discovery.md) |
| `history` | [history](../examples/history/order.go) | 정수 수량으로 같은 밀리초 체결 순서 복원 | [체결 순서 복원](history-reconstruction.md) |
| `tradecache` | [delta](../examples/delta/ledger.go) | 계산 중 도착 체결 보존, 미체결분 비례 반환 | [누적 Delta](delta-ledger.md) |
| `runtime` | [trigger](../examples/trigger/dispatcher.go) | 미처리 신호 인계, 1초 창과 종료 우선 처리 | [주문 트리거](order-trigger.md) |
| `execution`, `reconcile` | [execution](../examples/execution/executor.go) | 응답 유실 시 동일 ID 조회, WS/REST 확정 정산 | [주문 상태와 체결](order-execution.md) |
| `reservation`, `tradecache` | [capital](../examples/capital/capital.go) | 동시 예약 시 자금 중복 사용 차단 | [자금 예약](capital-management.md) |
| `tradecache`, `store` | [recovery](../examples/recovery/recovery.go) | 저널 체크포인트 재생, 구간 대조와 중복 방지 | [장애 복구](recovery.md) |

## 메모리 · 저널 · PostgreSQL

실시간 주문 판단은 메모리 캐시에서 수행한다. 상태 변경은 로컬 영속 저널에 먼저 기록하고, 비동기 기록기가 PostgreSQL에 반영한다. DB 쓰기가 지연돼도 주문 전송이 멈추지 않으며, 재시작 시에는 저널을 재생한 뒤 **보정 전** 저장 수량을 거래소 현재 수량과 대조해 필요한 경우에만 구간 이력을 조회한다. [연결·포지션 복구 상세](recovery.md)

```sh
go test -v ./examples/delta ./examples/trigger
go test -v ./examples/execution ./examples/recovery
```

[검증 명령과 측정 범위](../benchmarks/README.md) · [전체 문서 목록](../README.md#documentation)
