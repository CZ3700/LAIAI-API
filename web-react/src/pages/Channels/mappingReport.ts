export interface MappingConflict {
  channel_id: number;
  config_id: number;
  models: string[];
}
export interface MappingReport {
  scanned: number;
  conflicts: MappingConflict[];
}
export interface MappingPage extends MappingReport {
  revision: number;
  next_after: number;
}
export class RouteChangedError extends Error {}

const isId = (value: number) => Number.isSafeInteger(value) && value >= 0;

function validConflict(row: MappingConflict) {
  return isId(row?.channel_id) && row.channel_id > 0 && isId(row.config_id) &&
    Array.isArray(row.models) && row.models.length > 0 &&
    row.models.every(name => typeof name === 'string' && name.trim());
}

// A page counts parent channels. It may contain no findings, or multiple
// findings per channel when several upstream configurations are affected.
export async function scanMappings(
  load: (after: number) => Promise<MappingPage>,
  signal: AbortSignal,
  progress?: (count: number) => void,
): Promise<MappingReport> {
  let after = 0;
  let revision: number | undefined;
  const result: MappingReport = { scanned: 0, conflicts: [] };
  do {
    signal.throwIfAborted();
    const page = await load(after);
    signal.throwIfAborted();
    if (!isId(page?.revision) || !isId(page.scanned) || page.scanned > 100 ||
        !Array.isArray(page.conflicts) || !page.conflicts.every(validConflict) ||
        (!page.scanned && page.conflicts.length)) {
      throw new Error('Invalid mapping report');
    }
    if (revision !== undefined && page.revision !== revision) throw new RouteChangedError();
    if (!isId(page.next_after) || (page.next_after && (!page.scanned || page.next_after <= after))) {
      throw new Error('Invalid channel cursor');
    }
    revision = page.revision;
    after = page.next_after;
    result.scanned += page.scanned;
    for (const row of page.conflicts) result.conflicts.push(row);
    progress?.(result.scanned);
  } while (after);
  return result;
}
