# 운영 콘솔

[프로젝트 소개](../README.md) · [시연 GIF](../assets/animations/walkthrough.gif) · [시스템 구조](architecture.md)

운영 콘솔에 가상 지갑과 모의 거래소를 연결해 촬영한 화면 9장. 주소, 잔액, 수익률과 체결 시각은 시연용 데이터다.

## 지갑 분석과 선정

한 지갑의 BTC 롱과 ETH 숏을 별도 조합으로 집계한다. 전체 지갑에서 주소·코인·방향으로 범위를 좁히고 평균 수익률, 거래 횟수, 최대 손실률 등을 정렬해 비교한다.

![전체 지갑 통계와 필터](../assets/screenshots/wallets.png)

<details>
<summary>개별 지갑의 원천 통계</summary>

![지갑 상세](../assets/screenshots/wallet-detail.png)

</details>

추적 명단의 왼쪽은 원천 지갑의 거래 성과, 가운데는 내 계좌에서 비용을 뺀 성과, 오른쪽은 마지막으로 확인한 원천 포지션이다. 원천 수익률과 내 수익률이 다르면 [추종 오차](tracking-accuracy.md)와 수수료를 나눠 살펴본다. [순위 밖 지갑을 유지하는 조건](wallet-selection.md)

![BTC 롱 추적 명단](../assets/screenshots/tracked.png)

## 주문과 체결

원천 지갑은 0.3 BTC와 0.2 BTC를 나눠 샀다. 내 계좌의 첫 주문은 0.005 BTC다. 왼쪽의 두 체결이 가운데 주문에 어떻게 반영됐는지는 오른쪽 장부의 예약 기록에서 확인한다.

![진행 거래의 원천 체결, 계좌 주문, 누적 Delta](../assets/screenshots/live-detail.png)

잔량이 남았다면 [다시 판단할 신호](order-trigger.md)가 있었는지 확인한다. 이미 내보낸 주문이 있다면 [접수와 체결 상태](order-execution.md)를 먼저 확인하고 [미체결분 반환](delta-ledger.md) 기록을 대조한다.

<details>
<summary>거래소별 슬롯 배치</summary>

두 계좌는 통화와 슬롯을 각각 관리한다. [가용액과 예약액의 차이](capital-management.md)

![Coinone 원화 현물 BTC 매수](../assets/screenshots/live.png)

![Binance USDT 선물 SOL 숏](../assets/screenshots/binance.png)

</details>

<details>
<summary>완료 거래의 정산 내역</summary>

![책임 종료 시각, 순손익, 잔여 수량](../assets/screenshots/closed-detail.png)

</details>

## 운용 제어와 오류 기록

거래소를 끄면 신규 진입과 추가 진입은 막고 기존 거래의 정리는 계속한다. 오류함에는 연결이 끊긴 원인과 영향을 남긴다. 오류를 열람해도 처리 상태는 바뀌지 않는다.

<details>
<summary>거래소 설정과 오류함</summary>

![슬롯과 여유금 배분 설정](../assets/screenshots/settings.png)

![연결 오류가 미처리 상태로 남은 화면](../assets/screenshots/errors.png)

</details>

[연결 단절 실험](recovery.md)에서는 소켓이 다시 열린 시점과 계좌의 보유량이 목표에 도달한 시점을 따로 측정했다.
