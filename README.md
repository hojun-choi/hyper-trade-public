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

## 시스템 구조와 핵심 흐름 중심 설계

Hyper-trade는 Hyperliquid 공개 체결 스트림과 거래소 WS·REST 데이터를 모두 **메모리 상태 캐시**로 모아 실시간 판단을 메모리 위에서 완결한다. 원천 체결은 수신 시 디스크 저널(`fsync`) 없이 메모리에 즉시 합산하고, 실제 거래·계좌 상태가 확정되는 시점에만 로컬 영속 저널에 1회 일괄 기록한 뒤 PostgreSQL로 비동기 백업해 디스크·DB 지연이 주문 속도에 영향을 주지 않게 했다.

![메모리 캐시 정본 기반 실시간 엔진과 비동기 DB 분리 아키텍처](assets/diagrams/architecture.svg)

[운영 콘솔 14장](docs/console.md) · [수동 복구 시연](docs/console.md#수동-복구) · [복원 중 종료 요청](docs/console.md#복원-중-종료-요청)

### 왜 파편화된 패키지에서 핵심 흐름 중심 구조로 바꿨나

초기에는 `dispatch`, `strategy`, `execution`, `reconcile`, `closing` 등 여러 패키지로 잘게 나눴지만, 실거래 메인 로직을 **6개의 핵심 흐름(원천 변화 수신 · 신규 진입 · 주문/확정 · 종료/청산 · 장애 복구 · 최종 정산)**으로 구분해 **분기 판단은 하나의 제어 파일에 모으고, 세부 구현만 내부 함수와 하위 모듈로 분리**했다.

| 구분 | 기존 · 패키지별 판단 분산 | 선택 · 핵심 흐름 집중 + 세부 구현 분리 |
| :--- | :--- | :--- |
| **얻은 장점** | 개별 함수 단위 테스트와 재사용에 유리 | **사람과 AI 에이전트 모두 한 파일에서 전체 분기를 끝까지 추적**해 교차 흐름 버그 확률을 크게 낮춤 |
| **감수한 단점** | 조각 테스트는 통과해도 복구 중 종료·WS/REST 정정 같은 **교차 분기에서 숨은 차단 조건과 버그가 반복** | 제어 파일 하나의 코드량과 책임이 커짐 |
| **단점 보완** | — | 거래소 통신·수량 산식·원자적 예약·저널/DB 저장 같은 세부 구현은 하위 모듈로 분리하고, 6개 흐름(내부 구분 F1~F6)별 통합 테스트로 회귀 차단 |

![파편화된 패키지 구조에서 핵심 흐름 중심 구조로의 전환](assets/diagrams/single-controller.svg)

[시스템 구조와 6개 핵심 흐름 상세](docs/architecture.md)

---

## 핵심 설계와 트레이드오프

### 1. 체결 1:1 복사 대신 '포지션 추종' — 포지션당 단일 주문 큐와 누적 Delta

**원천 체결마다 개별 주문을 쌓는 대신, 포지션(계좌·코인)당 주문 큐를 하나만 운영하고 미처리 수량은 [누적 Delta 장부](docs/delta-ledger.md)로 합산했다.** 카피트레이딩의 목표는 Hyperliquid 체결을 그대로 복사하는 것이 아니라 **원천 포지션을 정확히 따라가는 것**이기 때문이다.

| 선택한 이유 (장점) | 감수한 위험 (트레이드오프) | 위험을 줄인 보완 설계와 검증 |
| :--- | :--- | :--- |
| • 체결이 수십 건으로 쪼개져도 **주문 큐 폭증을 막고**, 거래소 API 한도·WS·부분 체결 관리를 대폭 단순화<br>• 최소 주문 금액 미만 조각을 버리지 않고 다음 주문에 자연스럽게 합산 | **① 계산 중 유입된 체결 누락** | 계산 시작 기준과 계산 중 유입분을 별도 Delta로 분리 누적 → **첫 주문 `0.5` 계산 중 `0.5` 추가 유입 시 후속 주문으로 `0.5`를 채워 최종 포지션 크기(`1.0`)가 목표와 오차 없이 일치** (잔여 Delta `0`, 10/10회) |
| | **② 앞 주문 지연 시 뒤 신호 막힘** | 송신 직후 앞 주문의 몫·예약만 격리해 응답 불명(`UNKNOWN`)이어도 다음 Delta 주문 허용 → **30/30건 즉시 진입 (중앙값 0.602ms · p95 0.991ms)** |
| | **③ 합산·단일 큐로 인한 포지션 괴리** | HL과 실제 차이가 벌어지는지 아래 **실험 1·2**로 직접 검증 → **배경 5만 건 3ms대 전달, 401건 폭주 250ms 내 1.01% 수렴(평균 130ms) · 기준 구간 단가차 0%** |

[누적 Delta 장부](docs/delta-ledger.md) · [주문 트리거](docs/order-trigger.md) · [직접 합산 예제](examples/trigger/dispatcher_test.go)

### 2. REST 단독·WS 단독 대신 보완 구조 — WS 잠정 반영과 직렬 REST 확정

**REST 폴링만 쓰면 반응이 느리고, 계좌 WebSocket(WS)만 믿으면 누락·오차로 장부가 틀어진다. 그래서 반응 속도는 WS에, 최종 정합성은 REST에 맡기는 보완 구조를 선택했다.**

| 선택한 이유 (장점) | 감수한 위험 (트레이드오프) | 위험을 줄인 보완 설계와 검증 |
| :--- | :--- | :--- |
| • 계좌 WS로 포지션 변화를 **즉시 선반영**(속도)<br>• 거래소 정본인 REST로 자금·Delta를 **정확하게 정산**(정합성) | **① WS 누락·오차로 인한 포지션 괴리·자금 이중 차감** | WS 시점에는 포지션 캐시만 선반영하고 계좌 자금(예약 전액)과 Delta는 건드리지 않음. REST 종결 시 차액(`adjustment`)·사용액·미체결 반환을 한 번에 확정 → **WS 누락(`30→40`, `+10`)·과다(`50→40`, `−10`) 모두 정확히 보정, 재수신 중복 반환 0건** |
| | **② 최초 REST 확인과 정기 재조회 경합** | `주문 API → 상세·체결 REST`를 주문별 단일 직렬 경로로 묶어 최초 확인 중 1초 정기 재조회 개입 차단 → **최초 상세 조회 중복 호출 2회 → 1회** |

![WS 체결 알림과 REST 확정 시점에 따른 포지션·자금·Delta 반영 시점](assets/diagrams/confirmation.svg)

[주문 상태·체결·정산](docs/order-execution.md) · [체결 대조 코드](examples/execution/confirmation.go) · [슬롯별 자금 예약](docs/capital-management.md)

### 3. 동기 DB 트랜잭션 대신 인메모리 정본 — 메모리 캐시 · 로컬 저널 · 비동기 DB

**주문마다 PostgreSQL 트랜잭션을 동기 커밋하지 않고, 실시간 판단은 메모리 캐시에서 완결한 뒤 PostgreSQL은 비동기 백업으로 분리했다.**

| 선택한 이유 (장점) | 감수한 위험 (트레이드오프) | 위험을 줄인 보완 설계와 검증 |
| :--- | :--- | :--- |
| • 원천 체결 수신 시 디스크 저널·DB I/O를 제거해 폭주 유입에도 메모리에 즉시 합산<br>• DB 락 대기를 주문 경로에서 제거해 **3ms대 주문 전달** 유지<br>• 거래소 API 응답 대기 중 DB 트랜잭션 점유·롤백 불일치 제거 | **① 미저장 체결·DB 미반영 상태로 강제 종료·재기동 시 유실·중복 주문** | 원천 체결은 메모리에 즉시 합산하고 **주문 예약·확정·반환·종료·복구·정산·정상 종료 시점에만** 미기록 체결을 묶어 로컬 영속 저널에 1회 일괄 기록(전송 전 요청 ID 고정). 재기동 시 **HL 포지션·저장값(DB/저널)·거래소 현재 잔고를 비교**하고, 어긋나면 진입 시점부터 구간 체결을 전량 대조해 미저장 체결까지 중복 주문 없이 복원 → **DB 잠금 중 주문 정상 도달 · `SIGKILL` 재기동 중복 전송 0건 · 일치 50/50 조회 생략(0.082ms) · 불일치 50/50 단회 보정(재주문 0건)** |
| | **② 운영 중 예기치 못한 REST 체결 누락·장부 오차 발생** | WS·REST 정상 경로를 거쳤음에도 알 수 없는 이유로 체결 저장이 누락되거나 장부가 어긋난 것을 뒤늦게 발견해도, **원천 차이 보정(`ADJUST`)과 거래소 구간 체결 대조로 관리 포지션과 누적 Delta를 새로 합산·복원**해 정상 상태로 수렴 (불시 추격 주문 없이 다음 유효 신호에 합산) |
| | **③ 복구 이력 조회 중 긴급 청산 지연** | 복구 중 수동 종료 접수 시 목표 `0` 고정, 관리 수량 확인 즉시 조회 완료 전 청산 전달 → **50/50회 조회 완료 전 청산 전달(p50 0.302ms)** |

[연결·장애 복구](docs/recovery.md) · [구간 대조 코드](examples/recovery/range.go) · [저널 재생 시험](examples/recovery/recovery_test.go)

---

## 성능 및 추종 정확도 검증

### 실험 1 · 배경 체결 5만 건 환경의 주문 전달 지연

**5초간 다른 지갑의 체결 5만 건을 섞어 보냈을 때, 추적 신호 100건이 Coinone과 Binance 모의 거래소에 각각 100건의 주문으로 도착했다.** 중복 주문은 0건이었고, 도착 지연 중앙값(p50)은 **Coinone 3.574ms · Binance 3ms**였다.

| 모의 거래소 (배경 체결 5만 건) | p50 (중앙값) | p95 | p99 | 주문 일치 · 중복 |
|:---|---:|---:|---:|---:|
| Coinone | **3.574ms** | 5.619ms | **7.108ms** | 100/100 · 중복 0건 |
| Binance | **3ms** | 6ms | **7ms** | 100/100 · 중복 0건 |

[실험 1 상세 · 배경 부하별 지연](docs/performance.md)에서는 신호 송신부터 모의 거래소 주문 수신까지를 측정했다. 다음 실험에서는 **한 주문에서 체결이 수십~수백 건 연달아 쏟아질 때 포지션당 단일 주문 큐와 누적 Delta 구조가 목표 포지션과 체결 단가를 얼마나 정확히 따라가는지** 확인했다.

### 실험 2 · 한 주문이 여러 건으로 쏟아질 때의 포지션 추종

**원천 주문이 한 번에 체결되면 평균 2.4ms 만에 목표의 ±1% 안에 들어왔다(중앙 오차 0.15%).** 한 주문을 **401건**으로 쪼개 연속 전송한 극한 폭주에서도 체결당 디스크 저널 없이 메모리에 즉시 합산해 목표 대비 수량 차이의 중앙값이 **100ms 뒤 11.02% → 250ms 뒤 1.01%**로 수렴(평균 ±1% 도달 **130.1ms**)했고, 기준 구간 평균 체결 단가 차이는 **0%(0.00bp)**였다.

실제 Hyperliquid(HL) BTC 선물 시장에서 확인한 단일 주문 50건 중 47건은 1건, 최대는 11건으로 나뉘어 체결됐다. 이 실측 범위(**1·3·11건**)에 극한 스트레스 조건(**36·121·401건**)을 더해, 전송 간격(연속·50ms·250ms)과 가격 변동성(기준·상승·변동폭 20배)을 교차한 **20개 조건·240개 주문**을 시험했다.

![체결 폭주 시 시간 경과별 목표 수렴과 단일 주문 따라잡기](assets/charts/tracking-gap.svg)

| 주문당 체결 수 (연속 전송) | 100ms 뒤 | 250ms 뒤 | 평균 체결 단가 차이 |
|---:|---:|---:|---:|
| 1건 (일반 단일 체결) | 0.15% | **0.15%** | 0% |
| 11건 (시장 관측 최대) | 0.18% | **0.18%** | 0% |
| 121건 (고부하) | 1.12% | **1.12%** | 0% |
| **401건 (극한 폭주)** | **11.02%** | **1.01%** | **0%** |

- **분산 유입 시 더 정밀:** 같은 11건 분할도 50ms에 걸쳐 들어오면 수량 차이 중앙값이 0.18% → **0.14%**로 줄고, 401건 극한 폭주도 250ms 분산 시 **0.41%**(평균 38.5ms 도달)까지 축소된다.
- **최소 주문 금액 미만 잔량 보존:** 일부 조건에 남는 1% 안팎 차이는 지연이 아니라 거래소 최소 주문 금액(5 USDT = 0.05 BTC) 미만 잔량을 [Delta 장부](docs/delta-ledger.md)에 보존했다가 다음 주문에 합산하기 때문이다. 전 조건 240개 주문 중 3초 뒤 차이가 최소 주문 금액(5 USDT)을 넘긴 사례는 **0건**이다.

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
| 구조·데이터 | [시스템 구조와 핵심 흐름](docs/architecture.md) · [데이터 모델](docs/database.md) · [운영 콘솔](docs/console.md) |
| 수집·선정 | [지갑 발굴과 API 한도](docs/wallet-discovery.md) · [체결 순서 복원](docs/history-reconstruction.md) · [지갑 선정](docs/wallet-selection.md) |
| 주문·장부 | [실시간 처리](docs/realtime-processing.md) · [누적 Delta](docs/delta-ledger.md) · [주문 트리거](docs/order-trigger.md) |
| 실행·정산·복구 | [주문 상태·체결·최종 정산](docs/order-execution.md) · [자금 예약](docs/capital-management.md) · [장애 복구](docs/recovery.md) |
| 검증 | [실험 1 · 주문 전달 지연](docs/performance.md) · [실험 2 · 포지션 추종](docs/tracking-accuracy.md) · [실험 조건과 데이터](benchmarks/README.md) |
