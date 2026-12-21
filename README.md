# Hyper-trade

[![Verify](https://github.com/hojun-choi/hyper-trade-public/actions/workflows/verify.yml/badge.svg)](https://github.com/hojun-choi/hyper-trade-public/actions/workflows/verify.yml)

Hyperliquid 지갑의 체결을 추적해 계좌 규모에 맞춰 Coinone 현물과 Binance 선물에 주문을 내는 카피트레이딩 엔진.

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
    <td>Go 구현 발췌·독립 실행 예제, SQL 검증, 격리 실험 결과 공개 (지갑 선정 산식·실계좌 연동 비공개)</td>
  </tr>
  <tr>
    <td><strong>Documents</strong></td>
    <td><a href="docs/architecture.md">Architecture</a> · <a href="docs/console.md">Console</a> · <a href="benchmarks/README.md">Benchmarks</a></td>
  </tr>
</table>

## Overview

원천 지갑과 내 계좌의 자산 규모가 다르면 단순 주문 복사만으로는 포지션이 맞지 않는다. 비율을 줄이다 거래소 최소 주문 금액에 걸리거나, 보낸 주문이 일부만 체결되면서 이격이 쌓이기 때문이다.

이를 추적하기 위해 **원천 체결 · 계좌 주문과 체결 · 누적 Delta**를 별도 장부로 분리해, 내 주문에 반영한 수량과 아직 남은 수량을 구분해 기록한다.

![공개 체결을 지갑 분석과 실시간 주문으로 나누고 체결 결과를 장부에 반영하는 구조](assets/diagrams/architecture.svg)

<details>
<summary>운영 콘솔 시연 · 모의 데이터, 19초</summary>

![지갑 선정부터 계좌별 주문과 정산까지](assets/animations/walkthrough.gif)

[화면 9장 크게 보기](docs/console.md)

</details>

## Key Engineering

### 1. 체결 수신과 주문 전송

- **문제** — 공개 체결이 몰릴 때 이력 수집과 DB 쓰기까지 기다리면 주문 전송도 지연
- **설계** — [수신 큐](examples/stream/queue.go)와 주문 처리 분리. 메모리에서 주문 판단, 로컬 저널 기록 후 PostgreSQL에 비동기 반영
- **검증** — 5초간 배경 체결 5만 건 주입. 추적 신호 전송부터 Coinone 모의 서버 주문 수신까지 **p50 4.57ms · p99 7.47ms** (100/100건 일치) · [순간 폭주와 비교](docs/performance.md)

### 2. 최소 주문 금액과 추종 오차

- **문제** — 최소 주문 금액보다 작은 매수가 반복되면 목표 수량과 실제 보유량의 차이가 누적
- **설계** — 미반영 수량을 [Delta 장부](examples/delta/ledger.go)에 적립. 다음 [주문 트리거](examples/trigger/dispatcher.go)에서 진입과 감축을 상계한 순량으로 주문 방향 결정
- **검증** — 소액 매수 두 건을 각각 버린 경우와 합산 주문한 경우의 목표 수량 대비 오차 **6.256% → 0.00625%** · [부분 체결과 재주문 결과](docs/tracking-accuracy.md)

### 3. 연결 단절과 서버 재시작

- **문제** — 원천 연결 단절 시 체결 누락, 주문 직후 서버 중단 시 중복 주문 위험
- **설계** — 재연결 시 원천 수량 차이를 보정하고 전량 종료를 우선 처리. 재시작 시 [저널 재생](examples/recovery/recovery.go) 후 [기존 주문 ID로 접수 여부 조회](examples/execution/executor.go)
- **검증** — 10초 단절 중 원천 지갑이 전량 매도한 사례에서 재접속 허용 **5.74초 후** 모의 계좌 잔량 0 확인. 별도 강제 종료 시험에서 재시작 후 중복 주문 **0건** · [추가 매수·감축 시 남은 이격](docs/recovery.md)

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
| 구조·데이터 | [아키텍처와 공개 코드](docs/architecture.md) · [데이터 모델](docs/database.md) · [운영 콘솔](docs/console.md) |
| 수집·선정 | [지갑 발굴과 API 한도](docs/wallet-discovery.md) · [체결 순서 복원](docs/history-reconstruction.md) · [지갑 선정](docs/wallet-selection.md) |
| 주문·장부 | [실시간 처리](docs/realtime-processing.md) · [누적 Delta](docs/delta-ledger.md) · [주문 트리거](docs/order-trigger.md) |
| 실행·복구 | [주문 상태와 체결](docs/order-execution.md) · [자금 예약](docs/capital-management.md) · [장애 복구](docs/recovery.md) |
| 검증 | [부하 실험](docs/performance.md) · [추종 정확도](docs/tracking-accuracy.md) · [실험 조건과 JSON](benchmarks/README.md) |