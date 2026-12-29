import type { TFunction } from 'i18next';

// The simulator returns these server-generated labels as text. Only replace
// complete, known templates. Keep the server's precision and custom names.
export function localizedBalanceCheck(t: TFunction, text: string) {
  const pass = /^余额 (\$-?\d+\.\d+) 覆盖预扣冻结 (\$-?\d+\.\d+)，放行进入上游转发。$/.exec(text);
  if (pass) return t('ui_channels.balance_covers_hold', { balance: pass[1], hold: pass[2] });
  const failure = /^余额 (\$-?\d+\.\d+) 低于预扣冻结 (\$-?\d+\.\d+)，线上将触发余额不足拦截。$/.exec(text)
    || /^钱包余额 \((\$-?\d+\.\d+)\) 低于预扣冻结 \((\$-?\d+\.\d+)\)，线上将被余额不足拦截。$/.exec(text);
  if (failure) return t('ui_channels.balance_below_hold', { balance: failure[1], hold: failure[2] });
  return text;
}

export function localizedDiscountIdentity(t: TFunction, text: string) {
  const manual = / \[手动折率: (\d+(?:\.\d+)?)x\]$/.exec(text);
  const identity = manual ? text.slice(0, manual.index) : text;
  const user = /^真实用户 (.+) \(分组: (.+), 折扣: (\d+(?:\.\d+)?)x\)$/.exec(identity);
  const level = /^用户等级: (.+) \(折扣: (\d+(?:\.\d+)?)x\)$/.exec(identity);
  const standard = /^默认标准用户 \((\d+(?:\.\d+)?)x\)$/.exec(identity);
  let label: string;
  if (user) label = t('ui_channels.trace_user', { name: user[1], group: user[2], rate: user[3] });
  else if (level) label = t('ui_channels.trace_user_level', { level: level[1], rate: level[2] });
  else if (standard) label = t('ui_channels.trace_standard_user', { rate: standard[1] });
  else return text;
  return manual ? label + ' · ' + t('ui_channels.trace_manual_rate', { rate: manual[1] }) : label;
}

export function localizedBillingFormula(t: TFunction, formula: string) {
  const hold = /^预扣冻结: (-?\d+\.\d+ USD)$/.exec(formula);
  if (hold) return t('channels.simulator.pre_deducted') + ' · ' + hold[1];
  const discount = /^有效折扣率 = (-?\d+\.\d+x)$/.exec(formula);
  if (discount) return t('channels.simulator.formula_discount') + ' = ' + discount[1];
  return formula;
}

export function traceRate(formula: string, value: number) {
  return /^(?:最终折扣倍率|时段倍率) = (-?\d+\.\d+)x$/.exec(formula)?.[1] ?? String(value);
}
