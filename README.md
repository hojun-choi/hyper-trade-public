# hyper-trade

> **Hyperliquid 지갑의 체결을 실시간 감시해 Coinone(현물)·Binance(선물)에 자동 카피 주문을 실행하는 Node.js + PostgreSQL 백엔드**

`2026.11 – 2026.12` · `1인 설계·개발` · `Node.js` · `PostgreSQL` · `SQL` · `Docker` · `Vanilla JS`

Hyperliquid에서 수익성이 높은 지갑을 발굴·선정하고, 해당 지갑의 포지션 변화를 **Coinone(KRW 현물)**과 **Binance(USDT 선물)**에서 자동으로 따라가는 카피 트레이딩 시스템입니다.  
누구나 전체 구조와 화면 기능을 한눈에 파악할 수 있도록 **레포 소개·구조도 → 실제 화면과 기능 소개 → 핵심 기술 문제 해결** 순서로 정리했습니다.

> **공개 범위 안내** — 시스템 아키텍처, 실제 운영 서버 UI 화면(개인 계좌 잔고 마스킹), 주요 기능과 PostgreSQL 병목 개선·실행 안전성 설계를 공개합니다. 실제 API 키, DB 접속 정보, 전략 파라미터, 운영 코드는 포함하지 않습니다.

---

## 1. 한눈에 보는 시스템 구조

![hyper-trade 시스템 아키텍처 및 실시간 데이터 흐름](assets/diagrams/system-architecture.gif)

| 계층 | 역할 | 핵심 설계 포인트 |
|---|---|---|
| **원천 관측** | Hyperliquid 공개 체결 WS·지갑 이력 API 수집 | `BTC·ETH·SOL·XRP` 8개 코인·방향 풀 단위로 지갑 통계 집계 |
| **백엔드 엔진** | 지갑 선정 · 추종 판정 · 주문 실행 (Node.js 단일 프로세스) | 추적·활성 조합만 메모리 캐시 선적재, 전송 직전 상태 재검증 |
| **PostgreSQL 원장** | 13개 테이블로 통계·주문 의도·포지션 귀속 관리 | DB 윈도우 함수(`row_number()`), 정렬 락, 조건부 유니크 인덱스 |
| **실행 거래소 & 콘솔** | Coinone(현물 LONG) · Binance(선물 LONG/SHORT) · 웹 콘솔 | 브라우저는 백엔드 HTTP API만 호출(거래소 직접 연결·키 노출 없음) |

---

## 2. 어떤 기능이 있고, 화면은 어떻게 동작하는가

### 주요 기능 요약

| 기능 영역 | 동작 방식 | 제공 화면 |
|---|---|---|
| **원천 지갑 발굴 · 통계 조회** | Hyperliquid 공개 체결을 수집해 **10만+ 지갑·코인·방향 조합**의 평균 수익률, 수익률 합, 거래 횟수, 최대 손실, 최초 진입 비율, 점수를 집계하고 주소·코인·방향으로 검색·필터링합니다. | `전체 지갑` |
| **일일 상위 지갑 자동 선정** | `BTC/ETH/SOL/XRP × LONG/SHORT` 8개 풀에서 매일 상위 25개 지갑을 선정합니다. **원천 지갑 통계(GROSS)**와 **내 계좌의 실제 운용 성과(NET)**를 분리해 보여주고, 지갑 잠금·수동 제외를 지원합니다. | `추적지갑` |
| **거래소별 독립 자동 카피 · 수동 종료** | 추적 지갑이 포지션을 열거나 줄이면 **Coinone(KRW 현물 LONG 전용)**과 **Binance(USDT 선물 LONG/SHORT)**에서 각 거래소 자금·슬롯 규칙에 맞춰 자동 주문을 실행합니다. 수동 종료 시에도 선택한 거래의 관리 수량만 안전하게 정리합니다. | `실거래` |
| **거래소 제어 · 슬롯 배분 · 연결 감시** | 거래소별 ON/OFF, 슬롯 수·비율, 소액 기준 금액을 버전 기준으로 저장합니다. 거래소를 OFF로 꺼도 기존 포지션을 강제 청산하지 않고 신규 진입만 차단하며, 각 거래소 API/WS 연결 상태를 실시간 확인합니다. | `설정·상태` |
| **운영 오류 기록 · 명시적 처리** | WS 단절이나 실행 오류를 `미처리 / 전체`로 구분해 저장하며, 단순 열람으로 사라지지 않고 운영자가 직접 확인 버튼을 눌렀을 때만 처리 기록을 남깁니다. | `오류함` |

---

### 실제 화면 워크스루 (UI Walkthrough)

실제 운영 중인 `hyper-trade` 웹 콘솔에서 녹화한 화면입니다. *(개인 계좌 잔고 금액만 마스킹 처리)*

![hyper-trade 웹 콘솔 주요 기능 시연](assets/hyper-trade-ui-walkthrough.gif)

- **1. 전체 지갑**: 10만+ 조합의 원천 통계를 점수·수익률 순으로 조회하고 코인·방향·지갑 주소로 즉시 필터링합니다.
- **2. 추적지갑**: 좌측 8개 코인·방향 풀을 전환하며 선정 명단, 원천 통계 vs 실제 운용 성과, 현재 관측 중인 원천 포지션을 확인합니다.
- **3. 실거래**: Coinone(현물)과 Binance(선물) 탭을 전환하며 가용 현금·운용 자산·슬롯·진행 중 포지션·정산 대기·완료 거래를 거래소별로 분리 관리합니다.
- **4. 설정·상태**: 거래소 ON/OFF·슬롯 배분 설정과 `시스템 상태` 탭의 거래소별 WS/API 제출 준비 상태를 확인합니다.
- **5. 오류함**: 발생한 원천 WS 단절·실행 오류 이력을 원인과 영향 범위와 함께 확인하고 수동으로 처리 표시합니다.

<details>
<summary><strong>화면별 고해상도 스크린샷 펼쳐보기 (6장)</strong></summary>

#### 1. 전체 지갑 (10만+ 조합 통계 & 필터링)
![전체 지갑](assets/screenshots/wallets.png)

#### 2. 추적지갑 (코인·방향 풀별 상위 25개 선정 & 원천/운용 성과 분리)
![추적지갑](assets/screenshots/tracked.png)

#### 3. 실거래 (거래소별 계좌·슬롯·포지션 독립 관리)
![실거래](assets/screenshots/live.png)

#### 4. 설정·상태 — 거래소 제어 및 슬롯 배분
![설정](assets/screenshots/settings.png)

#### 5. 설정·상태 — 거래소 API/WS 연결 및 제출 준비 상태 모니터링
![시스템 상태](assets/screenshots/system-status.png)

#### 6. 오류함 (미처리/전체 오류 이력 추적)
![오류함](assets/screenshots/errors.png)

</details>

---

## 3. 핵심 기술 문제 해결

### ① PostgreSQL 조회·락 경합·쓰기 병목 개선 (10만 지갑 기준)

![PostgreSQL 조회·락 경합·쓰기 병목 개선 비교](assets/diagrams/db-bottleneck-before-after.png)

| 개선 영역 | 개선 전 (병목) | 개선 후 (적용 구조) | 검증 결과 |
|---|---|---|---|
| **10만 지갑 선정**<br>*(격리 부하 테스트)* | 후보 67만 행 전체 앱 로드 · **7.37–7.58초**<br>동시 주문 트랜잭션 락 대기 위험 | DB 윈도우 함수(`row_number()`) 상위 필터링<br>PK 정렬 최소 락 + 낙관적 버전 배치 `UPDATE` | **0.746–0.771초 (약 10배 단축)**<br>동시 주문 갱신 **p95 3.3–3.4ms** |
| **서버 기동 캐시 복구** | 미추적 포함 **80만 행** 전체 적재<br>기동 21초+ 지연 및 메모리 부족(OOM) | 추적 중이거나 활성 책임이 있는 조합만 선적재<br>미추적 통계는 작업 시점 단건 조회로 분리 | 기동 메모리·복구 시간 대폭 축소 |
| **지갑 활동 시각 갱신** | 주소 1건당 트랜잭션 1개 개별 `UPDATE`<br>동일 시각에도 `version` 증가로 충돌 반복 | 메모리 중복 제거 → 주소순 정렬 락(데드락 방지)<br>최신 시각 변경 행만 JSON 배열 단일 배치 반영 | **단일 배치 TX (3 → 1)**<br>중복 쓰기·무변경 버전 증가 **0** |

#### 핵심 개선 패턴 (1) — 67만 행 앱 로드 제거 & 최소 락 일괄 반영
기존에는 선정 시점에 후보 67만 행을 전부 Node.js 메모리로 내려받아 정렬한 뒤 갱신했습니다. 이를 **DB 내부 윈도우 함수**로 풀별 상위 25개와 기존 추적·활성 행만 추려 반환하고, 반영 트랜잭션에서는 **PK 정렬 락 + 낙관적 버전 조건**으로 필요한 행만 짧게 잠그도록 바꿨습니다.

```sql
-- 1) 후보 67만 행 대신 DB 안에서 풀별 상위 25 + 기존 추적/활성 행만 선별
WITH ranked AS (
  SELECT id, pool_key, score, is_tracked, has_active_responsibility, version,
         row_number() OVER (
           PARTITION BY pool_key
           ORDER BY score DESC, id ASC
         ) AS rn
  FROM wallet_combo_stats
  WHERE is_eligible = true OR is_tracked = true OR has_active_responsibility = true
)
SELECT id, pool_key, is_tracked, version
FROM ranked
WHERE rn <= 25 OR is_tracked = true OR has_active_responsibility = true;

-- 2) 필요한 행만 PK 순으로 정렬 락 후 버전 일치 조건(낙관적 락)으로 일괄 갱신
UPDATE wallet_combo_stats AS t
SET is_tracked = v.next_tracked,
    version = t.version + 1
FROM jsonb_to_recordset($1::jsonb) AS v(id bigint, next_tracked boolean, expected_ver int)
WHERE t.id = v.id
  AND t.version = v.expected_ver;
```

#### 핵심 개선 패턴 (2) — 주소순 정렬 락 + 조건부 배치 UPDATE
실시간 체결마다 지갑 활동 시각을 건별로 `UPDATE`하면 쓰기 폭증과 락 순서 교차(데드락), 값이 같아도 `version`이 올라가는 충돌이 발생했습니다. 메모리에서 주소별 최신 시각만 모은 뒤 **주소 오름차순으로 락을 잡고, 기존보다 더 최신 시각인 행만** 단일 배치로 반영해 중복 쓰기와 불필요한 버전 증가를 없앴습니다.

> 자세한 쿼리 설계, 락 경합 분석, 조건부 유니크 인덱스 구조는 [DB 병목 개선 상세 문서](docs/db-optimization.md)에서 확인할 수 있습니다.

---

### ② 중복 주문 방지와 안전한 실행 제어

![중복 주문 방지 및 안전한 실행 제어 흐름](assets/diagrams/order-safety-flow.png)

- **주문 의도 선기록 & 중복 차단**: 거래소로 HTTP 요청을 보내기 전, 짧은 PostgreSQL 트랜잭션으로 주문 의도와 슬롯 점유를 먼저 커밋합니다. `UNIQUE(account_id, client_order_id)`와 조건부 유니크 인덱스(계정당 코인·슬롯 1개 제약)로 중복 주문 생성을 DB 제약 단계에서 차단합니다.
- **응답 유실 시 자동 재전송 금지**: 주문 전송 후 타임아웃이나 응답 유실이 발생하면 재전송하지 않고, 같은 `client_order_id`로 거래소 주문 상태를 대사해 중복 제출을 원천 방지합니다.
- **전송 직전 동기 재검증**: 요청 서명이 끝난 뒤 실제 전송 직전에 소유권·데이터 신선도·거래소 ON 상태를 한 번 더 확인하며, 조건이 어긋나면 HTTP POST를 0회로 차단합니다.
- **원천 체결 vs 내 실행 상태 분리**: Hyperliquid 원천 지갑의 포지션 변화와 내 거래소(Coinone·Binance)의 실제 체결·보유 수량을 섞지 않고 분리 계산합니다. 연결이 끊기면 신규 주문을 멈추고, 재연결 후 대조가 끝난 거래부터 남은 수량만 처리합니다.
- **거래소 OFF 및 수동 종료 안전 경계**: 거래소를 OFF로 전환해도 기존 열린 포지션을 강제 청산하지 않고 신규·추가 진입만 막습니다. 수동 종료 역시 계정 전체 가용 수량이 아니라 선택한 거래의 관리 수량과 허용 잔량만 대상으로 제한합니다.

---

## 기술 스택

| 영역 | 기술 | 선택 이유 |
|---|---|---|
| **Backend** | Node.js (ESM), `pg`, `decimal.js` | 최소 의존성 유지, 주문 경로의 SQL과 트랜잭션 경계를 직접 통제, 부동소수점 오차 없는 수량·손익 계산 |
| **Database** | PostgreSQL (13개 테이블) | 윈도우 함수·부분(조건부) 유니크 인덱스·행 단위 정렬 락으로 주문 의도와 통계 정합성 유지 |
| **Frontend** | Vanilla HTML/CSS/JS | 별도 빌드 의존성 없이 백엔드 HTTP API 기반 운영 콘솔 제공 |
| **Infra** | Docker | 운영 환경 격리 및 재현 가능한 배포 구성 |

---

## 상세 문서

- [PostgreSQL 병목 개선 상세](docs/db-optimization.md) — 10만 지갑 선정 10배 단축, 기동 캐시 선적재 축소, 정렬 락·조건부 배치 쓰기 설계
- [아키텍처 및 실행 안전성 상세](docs/architecture.md) — 계층 구조, 중복 주문 방지, 원천/실행 권위 분리, 수동 종료 안전 규약
