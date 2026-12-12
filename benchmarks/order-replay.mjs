// 동일한 입력을 구버전과 신버전 계산 함수에 각각 넣을 수 있도록 결과만 집계한다.
import { reduceHistorySamples } from '../src/history/history-samples.mjs';
import { scenario, shuffle, normalize } from './order-scenarios.mjs';

const covered = { complete: true, provedEnded: true };
for (const size of [100, 1000, 5000, 10000]) {
  const { edges, branchPoints } = scenario('unique', size);
  const summary = { size, branchPoints, correct: 0, held: 0, unexpected: 0 };
  for (let seed = 1; seed <= 6; seed++) {
    const fills = shuffle(edges, seed).map(normalize);
    const r = reduceHistorySamples({ fills, covered });
    if (r.reason === 'CHAIN_UNCONFIRMED') summary.held++;
    else if (r.completedSamples.length === 1 && r.completedSamples[0].firstFill.tid === '1'
      && r.progress.statsSignedQty === edges.at(-1).after && r.progress.statsInitialOid === '3'
      && r.progress.statsBoundary.keys.length === size) summary.correct++;
    else summary.unexpected++;
  }
  console.log(JSON.stringify(summary));
}
