-- 공개 예제에서는 점수가 이미 계산됐다고 가정한다.
WITH ranked AS (
  SELECT address, coin, direction,
         row_number() OVER (
           PARTITION BY coin, direction ORDER BY score DESC, address COLLATE "C"
         ) AS place
  FROM combo WHERE eligible
)
SELECT c.address, c.coin, c.direction, r.place
FROM combo c LEFT JOIN ranked r USING (address, coin, direction)
WHERE r.place <= 25 OR c.tracked OR c.responsible;
