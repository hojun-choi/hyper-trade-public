# Hyper-trade

Hyperliquid에서 지갑별 체결을 수집하고, 선정한 지갑의 포지션 변화를 Coinone 현물과 Binance 선물 주문으로 연결하는 백엔드입니다.

**1인 설계·개발·운영**　2026.11 – 2026.12　·　Node.js (ESM)　·　PostgreSQL　·　Docker　·　WebSocket

[시스템 구조와 주문 처리](docs/architecture.md) · [ERD](docs/erd.md) · [웹 콘솔 시연](docs/console.md) · [테스트와 운영 관측](docs/testing-and-operation.md)

## 주요 개선과 검증 결과

| 문제 | 변경 | 확인한 결과 |
|---|---|---|
| [추적 지갑 선정](docs/db-optimization.md) | SQL에서 코인·방향별 순위를 계산하고 필요한 행만 반환 | 지갑 10만 개 격리 시험에서 **7.37–7.58초 → 0.746–0.771초** |
| [신규 지갑의 첫 이력 조회](docs/history-api-optimization.md) | 최신 체결부터 읽고 필요한 만큼 과거로 확장 | 합성 체결 24,000건에서 **13회 → 7회**, 계산 결과 동일 |
| [동일 시각 체결 순서 복원](docs/order-stress.md) | 모든 체결을 한 번씩 사용하는 경로가 하나인지 검증 | 분기 사례 24개를 이전 버전은 모두 보류, 변경 후 **24개 모두 정확히 집계** |

### 1. 후보 67만 행을 Node.js에서 정렬하던 비용

![풀별 순위를 DB에서 계산해 선정 시간을 약 7.5초에서 0.77초로 줄인 비교](assets/topics/selection.png)

순위 밖으로 밀린 지갑도 기존 거래를 관리 중일 수 있습니다. 상위 25개와 기존 추적·관리 대상을 함께 읽고, 변경할 행만 잠급니다.

[설계와 측정 범위](docs/db-optimization.md) · [선정 SQL](sql/selection.sql) · [잠금과 갱신 SQL](sql/activity.sql) · [PostgreSQL 검증](tests/checks.sql)

### 2. 최근 1만 건을 계산하려고 과거 전체를 읽던 비용

![합성 체결 24,000건에서 요청 13회가 7회로 줄고 가중치가 1,461에서 644로 감소](assets/topics/history.gif)

최초 조회는 최신 2,000건의 시간 분포를 이용합니다. 이미 저장된 지갑은 마지막으로 확인한 구간부터 이어 읽습니다. 페이지 경계에서 1ms를 겹치고 중복을 제거합니다.

[페이지 경계와 실험 조건](docs/history-api-optimization.md) · [수집 코드](src/history/recent-history.mjs) · [벤치마크](benchmarks/history.mjs) · [결과 JSON](benchmarks/results/history.json)

## 실패해도 통계와 주문을 지키는 방법

### 3. 같은 밀리초에 체결이 몰리면 어떤 순서로 집계할까?

![체결 세 건을 모두 연결하는 유일한 경로를 찾아 완료 1건과 진행 수량 2를 구분](assets/topics/integrity.png)

이전에는 잔량 0에서 출발하는 체결이 두 개면 집계를 멈췄습니다. 이제는 작은 묶음을 직접 연결하고, 분기하면 전체 경로의 유일성을 검사합니다. **체결 1만 건과 분기점 3,333개**를 한 밀리초에 넣은 합성 시험에서 정렬 시간 중앙값은 **1.82ms**, p95는 **2.48ms**였습니다.

[정렬 원리](docs/data-integrity.md) · [릴리스 비교와 부하 시험](docs/order-stress.md) · [경로 탐색 코드](src/history/history-order.mjs) · [완전탐색 대조](tests/order.test.mjs)

### 4. 일반 이력을 읽는 중에도 추적 지갑을 먼저 갱신하기

![전역 한도와 일반 요청 한도를 함께 적용하고 응답 후 실제 비용으로 정산](assets/topics/budget.png)

[요청 우선순위](docs/rate-limit-scheduling.md) · [REST 한도 제어 코드](src/scheduler/rest-admission-gate.mjs) · [429 테스트](tests/gate.test.mjs) · [WebSocket 재연결](docs/websocket-sync.md)

### 5. 이전 작업이 끝나면서 새 요청을 지우는 문제

![요청 세대와 완료 세대를 따로 기록해 두 번째 요청을 보존](assets/topics/recovery.png)

[재시도와 중복 처리](docs/recovery-idempotency.md) · [완료 SQL](sql/completion.sql) · [거래소 응답이 사라졌을 때](docs/architecture.md)

## 직접 실행하기

Node.js 22 이상에서 실행합니다. PostgreSQL 검증에만 Docker가 필요합니다.

```sh
npm ci
npm test
npm run benchmark
npm run benchmark:order
npm run benchmark:replay
npm run benchmark:stress
npm run test:pg
```

공개 코드는 서비스에서 분리한 이력 수집·통계 계산·REST 한도 제어 모듈과 검증용 SQL입니다. 합성 체결과 임시 DB를 사용하며 거래소 키 없이 실행됩니다. 전략 점수 산식, 인증과 주문 전송 코드, 운영 데이터 원본은 제외했습니다. [실행 결과를 해석하는 법](docs/testing-and-operation.md)

## 실제 운영 화면

[웹 콘솔 시연과 화면 6장](docs/console.md)에서 지갑 통계, 추적 대상, 거래소별 계좌와 오류 처리 과정을 볼 수 있습니다.
