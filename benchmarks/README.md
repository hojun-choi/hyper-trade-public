# 실험 조건과 검증 방법

[Hyper-trade](../README.md) · [서버 패키지와 공개 예제](../docs/architecture.md#서버-패키지와-공개-예제)

`results/`에는 실제 Go 서버와 수집·집계 함수로 측정한 **격리 실험 결과**를 담았다. `make verify`는 공개한 Go 예제와 SQL의 동작을 검사한다. 서버 실험에 쓴 거래소 대역과 부하 발생기는 공개 범위에서 제외했다.

## 실험 환경

| 항목 | 조건 |
| :--- | :--- |
| 호스트 | Linux 한 대 · AMD Ryzen 7 7800X3D |
| 서버 | Go 1.26.8 · 임시 PostgreSQL |
| 주문 실험 | 같은 호스트의 합성 Hyperliquid 피드와 Coinone·Binance 모의 서버 |
| 이력·선정 실험 | 수집 함수와 순서 판별 함수 직접 호출 · PostgreSQL 18.7 후보 조회 |

## 결과와 측정 범위

### 주문 지연

[측정 표와 그래프](../docs/performance.md) · [throughput.json](results/throughput.json)

- **구간** — 원천 대역에서 신호를 보내기 직전부터 Coinone 대역이 주문을 받은 순간까지. 같은 프로세스의 단조 시계를 사용했다. Binance 측정은 1ms 단위다.
- **표본** — 지속 부하 5개 조건을 각각 5초씩 한 번 실행했다. 조건당 고유 신호 100건의 지연시간을 오름차순으로 정렬한 뒤 99번째 값을 p99로 썼다. 중복 신호 5건과 마지막 확인용 신호 1건은 제외했다.
- **처리량** — `backgroundFramesSent`는 보낸 배경 체결 수다. 배경 체결의 건별 처리 완료 시각은 기록하지 않았다. 모의 거래소는 주문만 접수했으므로 지연시간에 체결 대기는 들어가지 않는다.
- **폭주** — `status: check`인 두 조건은 마지막 확인용 주문도 도착하지 않았다. JSON의 지연시간은 도착한 소수 주문만 대상으로 한다. 배경과 추적 신호를 동시에 압축했고 생성기와 수신 대역이 같은 프로세스를 쓰므로 원인별 기여도는 분리할 수 없다.

### 추종 오차

[단계별 수량](../docs/tracking-accuracy.md) · [tracking.json](results/tracking.json)

Binance BTC 롱 한 거래를 10개 시점에서 관측했다. 가상 가격은 100 USDT/BTC, 최소 주문 금액은 5 USDT, 주문 단위는 0.001 BTC다. 이 실험에서는 원천 수량의 세 배를 독립적인 비교 목표로 뒀다.

`managedErrorQty`는 관리량에서 목표를 뺀 값이다. 본문에서는 절댓값을 목표로 나눴다. 목표가 0이면 비율 대신 잔량을 표시했다. 단순 비교 모델은 최소 금액을 넘긴 주문이 전량 체결된다고 가정한다. 고정 가격의 단일 사례로 시장 간 가격 차이, 슬리피지, 펀딩이나 수익률 차이는 측정하지 않았다.

### 연결 단절

[단절 시간별 결과](../docs/recovery.md) · [recovery.json](results/recovery.json)

Coinone 모의 계좌에서 추가 매수·부분 매도·전량 매도를 각각 정상 연결과 1초·3초·10초 차단 조건으로 한 번씩 실행했다. 총 12건이다. 프록시가 새 WebSocket 연결을 거절하는 동안 REST는 계속 허용했다. 차단 약 200ms 뒤 원천 체결을 한 번 보내고 후속 신호는 보내지 않았다.

| 기준 | 계산 방법 |
| :--- | :--- |
| 원천 체결 후 경과 시간 | JSON의 `timingMs`에 기록한 이벤트 시각. 원천 체결 발행이 0ms |
| 접속 허용 후 경과 시간 | 단절 조건에서 해당 시각 − `publishToUnblockMs` |
| 수량 회복 | 약 50ms마다 확인한 관리량과 모의 잔고가 각각 목표에서 0.00000001 BTC 이내 |
| 미회복 | 원천 체결 후 25초까지 수량 회복을 관측하지 못한 경우. `quantityRecoveryMs`는 `null` |

이 실험의 이격은 **목표 − 관리량**으로 기록했다. 양수는 보유량 부족, 음수는 초과다. 재연결 시간은 재시도 주기에 따라 달라지며 한 번 측정한 값이 복구 시간의 상한을 뜻하지 않는다.

### 주문 직후 강제 종료

모의 거래소가 주문을 접수한 뒤 DB 기록이 끝나기 전에 Go 서버를 `SIGKILL`로 종료했다. 같은 저널로 재시작한 뒤 중복 전송은 **0건**이었다. 이 시험은 연결 단절 12건과 별개로 진행한 통합 검증이다. 별도 JSON 집계 없이 [장애 복구 문서](../docs/recovery.md#주문-직후-프로세스-강제-종료)에 절차와 결과를 기록했다.

### 이력 수집과 지갑 선정

| 자료 | 측정 조건 |
| :--- | :--- |
| [history.json](results/history.json) | [최근 이력 조회](../docs/wallet-discovery.md)는 1ms 간격의 합성 체결 20만 건을 페이지당 최대 2천 건으로 반환. [순서 복원](../docs/history-reconstruction.md)은 같은 밀리초에 일어난 체결 2천 건을 역순으로 넣은 별도 시험 |
| [selection.json](results/selection.json) | [후보 조회](../docs/wallet-selection.md)는 지갑 10만 개, 적격 조합 80만 행, 기존 추적 200건, 진행 거래 0건. 두 번 예열 후 왕복 일곱 번 측정. 별도 실행계획 분석과 명단 저장 시간 제외 |

## 로컬 검증

[Makefile](../Makefile) · [GitHub Actions](../.github/workflows/verify.yml)

```sh
make test     # Go 예제만 실행
make race     # 경쟁 탐지 포함
make sql      # PostgreSQL 18 임시 컨테이너
make verify   # vet + race + sql
make bench    # 공개 예제의 동일 시각 체결 순서 판별 벤치마크
```

Go 1.22 이상과 Make가 필요하다. 경쟁 탐지에는 CGO와 C 컴파일러, SQL 검증에는 Docker가 필요하다. `make bench`는 공개 예제의 정수 연산을 측정한다. 제품의 십진 연산과 JSON 해석을 포함한 집계 시간과는 범위가 다르다.

`make sql`은 네트워크를 끈 컨테이너에서 임시 DB를 만들고 Unix 소켓으로 접속한다. 각 스크립트가 합성 데이터를 넣고 예상 결과를 확인한 다음 롤백한다. 단언이 실패하면 명령도 실패한다.

| 스크립트 | 통과 조건 |
| :--- | :--- |
| [selection.sql](../sql/selection.sql) | 상위 후보와 유지 대상을 합친 9행이 예상 집합과 일치 |
| [reservation.sql](../sql/reservation.sql) | 가용 0, 예약 100, 유효한 예약 3건 |
| [idempotency.sql](../sql/idempotency.sql) | 신규 2건, 중복 2건, 모순 1건 |
