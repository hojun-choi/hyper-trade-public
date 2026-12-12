# 원천 지갑과 내 계좌의 데이터를 어떻게 분리했나?

![원천 지갑 3개, 거래 실행 5개, 자금 관리 3개, 제어와 관측 4개 테이블](../assets/topics/erd.png)

지갑에서 관찰한 한 거래를 여러 계좌가 따라가면 계좌마다 주문, 체결 수량, 사용한 자금이 달라집니다. 지갑 통계는 한 번 계산하고 실행 이력은 계좌별로 남깁니다.

## 주요 외래 키

```mermaid
erDiagram
  wallet ||--o{ source_checkpoint : "코인별 진행"
  wallet ||--o{ combo : "코인과 방향별 통계"
  combo ||--o{ copy_cycle : "원천 조합"
  copy_cycle |o--o{ combo : "제한 발생 근거"
  execution_account ||--o{ copy_cycle : "실행 계좌"
  execution_account ||--o{ capital_bucket : "자금 슬롯"
  capital_bucket ||--o{ copy_cycle : "기본 슬롯"
  copy_cycle |o--o{ capital_bucket : "현재 점유"
  capital_bucket ||--o{ capital_claim : "배정"
  copy_cycle ||--o{ capital_claim : "사용 자금"
  copy_cycle ||--o{ order_intent : "주문 의도"
  execution_account ||--o{ order_intent : "제출 계좌"
  execution_account ||--o{ spot_lot : "현물 보유분"
  execution_account ||--o{ ownership_conflict : "귀속 충돌"
  copy_cycle |o--o{ spot_lot : "보유분 출처"
  copy_cycle |o--o{ ownership_conflict : "점유 거래"
```

## 테이블을 나눈 기준

| 데이터 | 키 또는 제약 | 분리한 이유 |
|---|---|---|
| wallet | address | 요청 번호와 완료 번호는 지갑당 하나 |
| source_checkpoint | address, coin | 방향이 바뀌어도 코인별 현재 수량과 이력 경계는 하나 |
| combo | address, coin, direction | 같은 코인의 LONG과 SHORT 통계를 독립적으로 유지 |
| copy_cycle | id, 관리 중인 계좌·코인과 계좌·슬롯에 부분 유일 인덱스 | 관리가 끝난 거래를 보존하면서 같은 자원의 동시 점유 차단 |
| order_intent | 계좌와 client_order_id 조합에 유일 제약 | 한 거래의 여러 주문과 재조회 구분 |
| capital_bucket, capital_claim | 계좌별 슬롯, 거래별 배정 내역 | 슬롯의 현재 점유와 거래별 사용 내역 분리 |

업무 테이블은 15개입니다. 위 외래 키 그림에 연결되지 않는 5개는 설정과 실행 제어를 저장하는 `settings`, `control_state`, 오류 기록 `operational_error`, 잔고 관측 `account_balance_observation`, 중복 실행을 제어하는 `execution_owner_fence`입니다. 운영 스키마의 마이그레이션 이력은 개수에서 제외했습니다.

[공개 검증용 축소 스키마](../tests/fixture.sql) · [선정과 잠금](db-optimization.md) · [처음으로](../README.md)
