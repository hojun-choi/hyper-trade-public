# Hyper-trade

[![Verify](https://github.com/hojun-choi/hyper-trade-public/actions/workflows/verify.yml/badge.svg)](https://github.com/hojun-choi/hyper-trade-public/actions/workflows/verify.yml)

Hyperliquid 지갑의 포지션 변화를 추적해 계좌 규모와 거래소 규정에 맞춰 **Coinone 현물**과 **Binance 선물**에 자동 주문·정산하는 Go 카피트레이딩 엔진.

![Hyper-trade 운영 콘솔 시연 · 모의 데이터로 지갑 선정부터 계좌별 주문과 정산까지](assets/animations/walkthrough.gif)

<table>
  <tr>
    <td><strong>Period</strong></td>
    <td>2026.11 – 2026.12 · 1인 설계·개발·운영</td>
  </tr>
  <tr>
    <td><strong>Stack</strong></td>
    <td>Go, PostgreSQL, WebSocket, Docker, Linux</td>
  </tr>
  <tr>
    <td><strong>Public Scope</strong></td>
    <td>Go 핵심 로직 발췌·독립 실행 예제, SQL 검증, 격리 실험 결과 공개 (지갑 선정 산식·실계좌 연동 비공개)</td>
  </tr>
  <tr>
    <td><strong>Quick Links</strong></td>
    <td><a href="docs/architecture.md">Architecture</a> · <a href="docs/console.md">Console (14장)</a> · <a href="docs/performance.md">실험 1 (지연)</a> · <a href="docs/tracking-accuracy.md">실험 2 (추종)</a> · <a href="benchmarks/README.md">Benchmarks</a></td>
  </tr>
</table>

---

## 아키텍처와 단일 제어자 리팩토링

카피트레이딩은 원천 지갑과 내 계좌의 자금 규모·최소 주문 금액·체결 결과가 달라 단순 주문 복사로 맞지 않는다. 최소 금액에 못 미친 매수는 다음 신호에 합쳐야 하고, 응답만 유실된 주문은 재전송하면 안 된다.

Hyper-trade는 이를 구분하기 위해 **원천 포지션 변화**, **내 주문에 배정한 몫**, **아직 주문하지 않은 잔량(Delta)**을 분리해 장부로 관리한다. 공개 체결 스트림은 한 번만 수신해 **지갑 분석 경로**와 **계좌별 실시간 주문 경로**로 나눠 처리한다.

![공개 체결을 지갑 분석과 실시간 주문으로 나누고 체결 결과를 장부에 반영하는 구조](assets/diagrams/architecture.svg)

[운영 콘솔 14장](docs/console.md) · [수동 복구 시연](docs/console.md#수동-복구) · [복원 중 종료 요청](docs/console.md#복원-중-종료-요청)

### 왜 파편화된 판단을 단일 제어자(F1~F6)로 통합했나

초기에는 Go 단위 테스트를 작성하기 쉽도록 주문·체결·복구·종료 판단을 `dispatch`, `strategy`, `execution`, `reconcile`, `closing` 등 여러 패키지로 잘게 나눴다. 하지만 실제로 문제가 생긴 지점은 개별 함수가 아니라 **큰 업무 흐름이 교차하는 분기**(복구 도중 수동 종료, WS 선반영 후 REST 정정, 미체결 주문 중 신규 신호 등)였다.

- 조각별 단위 테스트는 모두 통과해도, 실제 흐름에서는 하위 모듈에 숨은 차단 조건 때문에 주문이 막히거나 중복 처리됐다.
- 코드가 여러 파일로 파편화되자 **사람이 읽을 때도, AI 에이전트가 읽을 때도 특정 분기를 놓치는 문제**가 반복됐다.

이를 해결하기 위해 **F1~F6 전체 실거래 흐름의 진행·보류·재개·종료 판단은 단일 제어자(`live_trade.go`)에 집중**하고, 거래소 통신·수량 산식·원자적 예약·저장 같은 세부 구현만 하위 모듈로 분리했다. 한 파일에서 전체 업무 흐름과 분기를 추적할 수 있게 되면서 **가독성과 분기 단순화가 크게 개선됐고, 교차 흐름 버그를 빠르게 잡아낼 수 있었다.**

![파편화된 업무 판단을 F1~F6 단일 제어자로 통합한 리팩토링 구조](assets/diagrams/single-controller.svg)

[아키텍처 상세와 F1~F6 구조](docs/architecture.md)

---

## 핵심 설계와 검증

### 1. 계산 중 유입 체결의 분리 누적과 독립 주문 처리

- **문제:** 주문을 계산하는 사이 새 체결이 들어오거나, 앞 주문이 아직 미체결·응답 불명(`UNKNOWN`)일 때 같은 코인의 주문을 일괄 차단하면 추종이 밀리고 신호가 누락된다.
- **설계:** 이번 체결 변화량과 기존 미처리 Delta를 합쳐 이번 주문 몫으로 분리하고, 계산 도중 들어온 체결은 별도 Delta에 누적한다. 앞 주문은 자기 몫과 자금 예약만 격리한 채 독립적으로 결과를 확인하며, 새 Delta의 주문 판단을 막지 않는다.
- **검증:** 첫 주문 `0.5`를 계산하는 사이 `0.1`씩 5회 추가 체결을 보낸 시험 10회에서 **추가 체결 50건 누락 0건**. 기존 주문 결과가 `UNKNOWN`인 상태에서 새 신호 `0.3`을 넣은 30회 모두 이전 예약을 유지한 채 **30/30건 즉시 전송 진입(중앙값 0.602ms · p95 0.991ms)**.

[직접 합산 예제](examples/trigger/dispatcher_test.go) · [누적 Delta 장부](docs/delta-ledger.md) · [주문 트리거](docs/order-trigger.md)

### 2. WS 잠정 반영 · REST 확정 정산과 직렬 조회 분리

- **문제:** 계좌 WebSocket(WS) 체결 알림은 빠르지만 누락·오차가 있을 수 있다. 또한 주문 직후 REST 확인이 끝나기 전에 1초 주기 재조회가 끼어들면 같은 주문을 중복 조회하거나 예약 해소가 꼬인다.
- **설계:** WS 체결은 포지션에만 잠정 반영하고 자금 예약은 주문 전액을 유지한다. 이후 **주문 API → 거래소별 상세·체결 REST 확인**을 단일 직렬 경로로 처리해, REST 확정 체결량 기준으로 포지션 보정(`adjustment`)·확정 사용액·미체결 Delta 반환을 한 번에 확정한다. 최초 확인 중에는 정기 재조회가 개입하지 않고, 실패·불명·미종결 주문만 재조회 대상으로 인계한다.
- **검증:** `100` 예약 주문에서 WS `50`(또는 `30`) 관측 후 REST `40` 종결 시 포지션 보정 `−10`(`+10`), 확정 사용 `40`, 가용 반환 `60`, 동일 결과 재수신 시 **추가 반환 0건**. 최초 REST 확인 중 정기 재조회 중복 호출 **수정 전 2회 → 수정 후 1회**.

![잠정 체결과 최종 체결을 구분한 자금 흐름](assets/diagrams/confirmation.svg)

[체결 대조 코드](examples/execution/confirmation.go) · [주문 상태와 체결](docs/order-execution.md) · [슬롯별 자금 예약](docs/capital-management.md) · [정정 시 차액 계산](examples/delta/confirmed_return.go)

### 3. 양 거래소 공통 구간 복구와 복구 중 수동 종료 우선 처리

- **문제:** 재시작이나 연결 단절 시 거래소마다 복구 규칙이 다르고 개별 주문 상세 조회 실패 하나로 전체 복구가 멈추면, 장부와 실제 보유량이 어긋난 채 운영이 지연된다.
- **설계:** Coinone과 Binance를 **HL 포지션 최초 진입 시각 기준의 단일 구간 복구**로 통일했다. 저널 재생 후 저장 수량과 현재 REST 수량을 먼저 비교해 일치하면 전체 이력 조회를 건너뛰고, 불일치하거나 수동 복구를 요청하면 구간 체결을 대조해 누락분만 한 번 보정한다. Coinone은 최초 진입 직전 개인 보유량을 기록해 자동 거래 관리량만 분리한다. 복구 도중 수동 종료 요청이 들어오면 목표를 0으로 고정하고, 관리 수량이 확인되는 즉시 이력 조회 완료를 기다리지 않고 청산한다.
- **검증:** 저장값 일치 **50/50회 전체 이력 조회 생략**, 불일치 **50/50회 구간 대조·단회 보정(재주문 0건)**, 복구 이력 조회 지연 중 수동 종료 **50/50회 조회 완료 전 청산 주문 전달**. 주문 직후 `SIGKILL` 강제 종료 재기동 시험에서 **중복 전송 0건**.

[구간 대조 코드](examples/recovery/range.go) · [연결·포지션 복구](docs/recovery.md) · [재생 중단 시험](examples/recovery/recovery_test.go)

---

## 성능 및 추종 정확도 검증

### 실험 1 · 배경 체결 5만 건 환경의 주문 전달 지연

**5초간 다른 지갑의 체결 5만 건을 섞어 보냈을 때, 추적 신호 100건이 Coinone과 Binance 모의 거래소에 각각 100건의 주문으로 도착했다.** 중복 주문은 0건이었고, 도착 지연 중앙값(p50)은 **Coinone 3.574ms · Binance 3ms**였다.

| 모의 거래소 (배경 체결 5만 건) | p50 (중앙값) | p95 | p99 | 주문 일치 · 중복 |
|:---|---:|---:|---:|---:|
| Coinone | **3.574ms** | 5.619ms | **7.108ms** | 100/100 · 중복 0건 |
| Binance | **3ms** | 6ms | **7ms** | 100/100 · 중복 0건 |

[실험 1 상세 · 배경 부하별 지연](docs/performance.md)에서는 신호 송신부터 모의 거래소 주문 수신까지를 측정했다. 다음 실험에서는 **한 주문에서 체결이 수십~수백 건 연달아 쏟아질 때 실제 보유량과 체결 단가가 목표를 얼마나 정확히 따라가는지** 확인했다.

### 실험 2 · 한 주문이 여러 건으로 쏟아질 때의 포지션 추종

**원천 주문이 한 번에 체결되면 평균 2.3ms 만에 목표의 ±1% 안에 들어왔다(중앙 오차 0.15%).** 한 주문을 **401건**으로 쪼개 연속 전송한 극한 폭주에서도 목표 대비 수량 차이의 중앙값이 **100ms 뒤 26.09% → 1초 뒤 2.43% → 2초 뒤 0.69%**로 수렴했고, 평균 체결 단가 차이는 **0.00083%**에 그쳤다.

실제 Hyperliquid(HL) BTC 선물 시장에서 확인한 단일 주문 50건 중 47건은 1건, 최대는 11건으로 나뉘어 체결됐다. 이 실측 범위(**1·3·11건**)에 극한 스트레스 조건(**36·121·401건**)을 더해, 전송 간격(연속·50ms·250ms)과 가격 변동성(기준·상승·변동폭 20배)을 교차한 **20개 조건·240개 주문**을 시험했다.

![체결 폭주 시 시간 경과별 목표 수렴과 단일 주문 따라잡기](assets/charts/tracking-gap.svg)

| 주문당 체결 수 (연속 전송) | 100ms 뒤 | 1초 뒤 | 2초 뒤 | 평균 체결 단가 차이 |
|---:|---:|---:|---:|---:|
| 1건 (일반 단일 체결) | 0.15% | 0.15% | **0.15%** | 0% |
| 11건 (시장 관측 최대) | 1.72% | 1.72% | **1.72%** | 0% |
| 121건 (고부하) | 19.82% | 1.08% | **1.08%** | 0% |
| **401건 (극한 폭주)** | **26.09%** | **2.43%** | **0.69%** | **0.00083%** |

- **분산 유입 시 더 정밀:** 같은 11건 분할도 50ms에 걸쳐 들어오면 수량 차이 중앙값이 1.72% → **0.15%**로 줄어 단일 체결과 같은 수준이 된다.
- **최소 주문 금액 미만 잔량 보존:** 11건 등에서 남는 1~2%대 차이는 지연이 아니라 거래소 최소 주문 금액(5 USDT = 0.05 BTC) 미만 잔량을 [Delta 장부](docs/delta-ledger.md)에 보존했다가 다음 주문에 합산하기 때문이다. 전 조건 240개 주문 중 3초 뒤 차이가 0.05 BTC를 넘긴 사례는 **0건**이다.

[실험 2 상세 · 전체 경로와 가격 영향](docs/tracking-accuracy.md) · [20개 조건과 계산 방법](benchmarks/README.md#포지션-추종) · [주문별 측정값 240건](benchmarks/results/orders.csv)

---

## Verify Locally

외부 의존성 없이 Go 1.22+ 표준 라이브러리만으로 실행할 수 있다. `-race`에는 CGO와 C 컴파일러가 필요하다.

```sh
go test -race -count=1 ./...
go test ./examples/history -run '^$' -bench BenchmarkOrderSameMs -benchmem
```

Docker와 Make가 있으면 `make verify`로 Go 정적 검사, 경쟁 탐지, PostgreSQL 18 검증을 한 번에 실행할 수 있다. [GitHub Actions](.github/workflows/verify.yml)도 같은 [Makefile](Makefile)을 사용한다.

SQL 검증: [후보 선정](sql/selection.sql) · [자금 예약](sql/reservation.sql) · [중복 처리](sql/idempotency.sql)

## Documentation

| 영역 | 문서 |
| :--- | :--- |
| 구조·데이터 | [아키텍처와 단일 제어자](docs/architecture.md) · [데이터 모델](docs/database.md) · [운영 콘솔](docs/console.md) |
| 수집·선정 | [지갑 발굴과 API 한도](docs/wallet-discovery.md) · [체결 순서 복원](docs/history-reconstruction.md) · [지갑 선정](docs/wallet-selection.md) |
| 주문·장부 | [실시간 처리](docs/realtime-processing.md) · [누적 Delta](docs/delta-ledger.md) · [주문 트리거](docs/order-trigger.md) |
| 실행·복구 | [주문 상태와 체결](docs/order-execution.md) · [자금 예약](docs/capital-management.md) · [장애 복구](docs/recovery.md) |
| 검증 | [실험 1 · 주문 전달 지연](docs/performance.md) · [실험 2 · 포지션 추종](docs/tracking-accuracy.md) · [실험 조건과 데이터](benchmarks/README.md) |
