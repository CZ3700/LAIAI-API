export type ProbeJob = { model: string; key: string; subId?: number };

export function probeJobs(models: string[], members?: { id: number; status?: number }[]): ProbeJob[] {
  const active = members?.filter(member => (member.status ?? 1) === 1);
  return [...new Set(models)].flatMap(model =>
    active?.map(({ id }) => ({ model, key: `${model}_${id}`, subId: id })) ?? [{ model, key: model }],
  );
}

export async function runProbeQueue(jobs: ProbeJob[], signal: AbortSignal, run: (job: ProbeJob) => Promise<boolean>) {
  let next = 0;
  let failures = 0;
  async function worker() {
    while (!signal.aborted && next < jobs.length) {
      if (!await run(jobs[next++])) failures++;
    }
  }
  await Promise.all(Array.from({ length: Math.min(3, jobs.length) }, worker));
  return failures;
}

export function parseProbeBody(raw: string): Record<string, unknown> {
  const parsed = JSON.parse(raw);
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new TypeError('Expected a JSON object');
  return parsed;
}
