// 정확 10진 연산. 금액·수량·비율은 문자열만 다루고 JS number로 변환하지 않는다.
// decimal.js는 잠금 파일에 고정된 동일 버전을 사용한다. 반올림 기본값은 HALF_UP이다.

import DecimalJs from 'decimal.js';

export const Decimal = DecimalJs;

DecimalJs.set({
  precision: 60,
  rounding: DecimalJs.ROUND_HALF_UP,
  toExpNeg: -40,
  toExpPos: 40,
});

const ROUNDING = Object.freeze({
  UP: DecimalJs.ROUND_UP,
  DOWN: DecimalJs.ROUND_DOWN,
  CEIL: DecimalJs.ROUND_CEIL,
  FLOOR: DecimalJs.ROUND_FLOOR,
  HALF_UP: DecimalJs.ROUND_HALF_UP,
});

export class DecimalError extends Error {
  constructor(message) {
    super(message);
    this.name = 'DecimalError';
  }
}

function toDecimal(value, label = 'value') {
  if (value instanceof DecimalJs) return value;
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (trimmed === '' || !/^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/.test(trimmed)) {
      throw new DecimalError(`${label} must be a decimal string, got '${value}'`);
    }
    return new DecimalJs(trimmed);
  }
  throw new DecimalError(`${label} must be a decimal string, got ${typeof value}`);
}

function normalize(value) {
  const text = value.toString();
  if (text === '-0') return '0';
  return text;
}

export function dec(value, label = 'value') {
  return toDecimal(value, label);
}

export function add(a, b) {
  return toDecimal(a, 'a').plus(toDecimal(b, 'b'));
}

export function sub(a, b) {
  return toDecimal(a, 'a').minus(toDecimal(b, 'b'));
}

export function mul(a, b) {
  return toDecimal(a, 'a').times(toDecimal(b, 'b'));
}

export function div(a, b, { scale = 18, rounding = 'HALF_UP' } = {}) {
  const divisor = toDecimal(b, 'b');
  if (divisor.isZero()) throw new DecimalError('division by zero');
  const mode = ROUNDING[rounding];
  if (mode === undefined) throw new DecimalError(`unknown rounding '${rounding}'`);
  return toDecimal(a, 'a').dividedBy(divisor).toDecimalPlaces(scale, mode);
}

export function cmp(a, b) {
  return toDecimal(a, 'a').comparedTo(toDecimal(b, 'b'));
}

export function quantize(value, scale, rounding = 'HALF_UP') {
  const mode = ROUNDING[rounding];
  if (mode === undefined) throw new DecimalError(`unknown rounding '${rounding}'`);
  return toDecimal(value, 'value').toDecimalPlaces(scale, mode);
}

export function isZero(value) {
  return toDecimal(value, 'value').isZero();
}

export function abs(value) {
  return toDecimal(value, 'value').abs();
}

export function maxD(a, b) {
  return cmp(a, b) >= 0 ? toDecimal(a, 'a') : toDecimal(b, 'b');
}

export function sum(values) {
  let total = new DecimalJs(0);
  let index = 0;
  for (const value of values) {
    total = total.plus(toDecimal(value, `values[${index}]`));
    index += 1;
  }
  return total;
}

export function toString(value) {
  return normalize(toDecimal(value, 'value'));
}

// 코인 수량의 영속 단위. 절댓값을 8자리에서 내리므로 음수 부호를 보존한다.
export function quantity8(value) {
  if (value === null || value === undefined) return null;
  return normalize(quantize(value, 8, 'DOWN'));
}

// DB numeric(28,8) 수량 컬럼에 그대로 바인딩할 수 있는지 확인한다.
export function assertQuantity8(value, label = 'quantity') {
  const text = quantity8(value);
  if (text === null) throw new DecimalError(`${label} is required`);
  const parsed = toDecimal(text, label);
  if (parsed.decimalPlaces() > 8) throw new DecimalError(`${label} exceeds 8 decimal places`);
  if (parsed.abs().greaterThanOrEqualTo(new DecimalJs('1e20'))) {
    throw new DecimalError(`${label} exceeds numeric(28,8) integer digits`);
  }
  return text;
}
