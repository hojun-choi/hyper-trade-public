# 시스템 구조

[Hyper-trade](../README.md) · [데이터 모델](database.md) · [운영 콘솔](console.md)

공개 체결 스트림은 하나지만 **지갑 데이터 수집과 계좌별 주문 실행은 독립된 경로로 처리한다.**

예를 들어 두 지갑 A와 B가 같은 시각에 BTC를 샀다. Coinone 계좌가 이미 A의 BTC를 따라가고 있다면 B의 체결은 지갑 통계에 반영하되 A의 주문 수량에는 더하지 않는다. Binance 계좌는 자체 거래 상태를 기준으로 따로 판단한다.

![공개 체결이 지갑 분석과 주문 실행으로 갈라지는 구조](../assets/diagrams/architecture.svg)

## 체결 한 건의 처리 순서

1. **수신** — Hyperliquid `trades` 스트림에서 체결을 읽는다. 새 주소는 이력 수집 대상으로 등록하고 추적 중인 주소의 포지션은 바로 갱신한다.
2. **귀속** — 계좌별로 해당 코인을 관리하는 거래가 있는지 확인한다. 첫 진입이라면 지갑의 선정 상태, 거래 방향, 계좌 준비 상태와 빈 슬롯을 확인한다.
3. **계산** — 원천 수량의 변화를 Delta 장부에 적립한다. 판단을 시작할 때까지 쌓인 수량을 이번 계산에 쓰고 이후의 체결은 다음 판단에 남긴다.
4. **전송** — 원천 수량과 계좌 자금을 각각 예약한다. 송신이 끝나면 거래소의 응답을 기다리는 중에도 다음 계산을 시작할 수 있다.
5. **대조** — 거래소에서 확인한 체결만 보유량에 반영한다. 주문이 끝나면 미체결분을 돌려놓고 거래를 닫을 때 잔량과 수수료를 확인한다.

## 서버 패키지와 공개 예제

서버에서는 `runtime`이 원천 관측과 계좌별 주문 처리를 연결한다. 공개 예제는 각 단계의 구현을 발췌하거나 동작을 독립적으로 검증할 수 있게 단순화했다.

| 서버의 `internal/` 패키지 | 공개한 코드 | 예제에서 확인할 동작 | 상세 문서 |
| :--- | :--- | :--- | :--- |
| `hyperliquid` | [stream](../examples/stream/queue.go) | 수신 큐 삽입·소비, 이전 연결의 이벤트 폐기 | [실시간 처리](realtime-processing.md) |
| `hyperliquid`, `source` | [scheduler](../examples/scheduler/gate.go) | 일반 이력과 우선 조회의 요청 예산 공유 | [지갑 발굴](wallet-discovery.md) |
| `history` | [history](../examples/history/order.go) | 정수 수량으로 같은 시각의 체결 순서 판별 | [체결 순서 복원](history-reconstruction.md) |
| `tradecache` | [delta](../examples/delta/ledger.go) | 계산 중 도착한 체결 보존, 미체결분 반환 | [누적 Delta](delta-ledger.md) |
| `runtime` | [trigger](../examples/trigger/dispatcher.go) | 미처리 신호를 다음 판단에 넘기는 조건 | [주문 트리거](order-trigger.md) |
| `execution`, `reconcile` | [execution](../examples/execution/executor.go) | 응답 유실 시 동일 ID로 주문 조회 | [주문 상태와 체결](order-execution.md) |
| `reservation`, `tradecache` | [capital](../examples/capital/capital.go) | 동시 예약 시 같은 자금의 중복 사용 방지 | [자금 예약](capital-management.md) |
| `tradecache`, `store` | [recovery](../examples/recovery/recovery.go) | 파일 체크포인트 기반 저널 재생과 중복 방지 | [장애 복구](recovery.md) |

## 메모리, 저널, PostgreSQL

실시간 주문 판단은 메모리에서 계좌와 거래 상태를 읽는다. 변경은 로컬 저널에 먼저 남기고 기록기가 PostgreSQL에 반영한다. DB 쓰기가 밀려도 주문 전송을 이어갈 수 있지만, 그사이에 서버가 멈추면 DB만 읽어서는 마지막 주문을 알 수 없다.

재시작 시 저널을 재생한 뒤 미결 주문과 잔고를 거래소 기록에 맞춘다. 원천 소켓만 끊긴 경우에는 그사이 원천 지갑의 포지션이 어떻게 바뀌었는지 확인한다.

[두 장애의 복구 순서와 실험 결과](recovery.md)

## 공개 예제 실행

저장소 루트에서 `go test -race -count=1 ./...`로 Go 예제 8개를 검사한다. `make verify`는 Go 정적 검사와 PostgreSQL 검증까지 포함한다. 주문 판단과 복구 경로만 확인하려면 아래 네 패키지를 지정한다.

```sh
go test -v ./examples/delta ./examples/trigger
go test -v ./examples/execution ./examples/recovery
```

[검증 명령과 측정 범위](../benchmarks/README.md) · [전체 문서 목록](../README.md#documentation)
