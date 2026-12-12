import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { setTimeout as sleep } from 'node:timers/promises';

const read = path => readFileSync(new URL(path, import.meta.url), 'utf8');
const sql = [read('fixture.sql'), 'CREATE TEMP VIEW selected AS', read('../sql/selection.sql'),
  read('../sql/activity.sql'), read('../sql/completion.sql'), read('checks.sql')].join('\n');
const docker = (args, input) => execFileSync('docker', args, { input, encoding: 'utf8' }).trim();
const id = docker(['run', '--rm', '-d', '--network', 'none', '--tmpfs', '/var/lib/postgresql:rw',
  '-e', 'POSTGRES_HOST_AUTH_METHOD=trust', 'postgres:18']);
try {
  for (let attempt = 0; ; attempt++) {
    try {
      docker(['exec', id, 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres']);
      break;
    } catch (error) {
      if (attempt >= 100) throw error;
      await sleep(300);
    }
  }
  docker(['exec', '-i', id, 'psql', '-X', '-U', 'postgres', '-v', 'ON_ERROR_STOP=1'],
    'SET plpgsql.check_asserts = on;\n' + sql);
  console.log('PostgreSQL 18 검증 통과 — 풀별 선정, 활동 시각, 버전 충돌, 중복 완료, 조회 종료 역행, 새 요청 보존');
} finally {
  docker(['stop', '-t', '3', id]);
}
