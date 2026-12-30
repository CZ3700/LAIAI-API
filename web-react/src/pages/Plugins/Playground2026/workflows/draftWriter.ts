export type DraftState = 'saved' | 'dirty' | 'saving' | 'error';

// Only one PATCH may reach the server at a time. Edits made while the network
// is slow replace the pending draft, never the snapshot already being sent.
export function createDraftWriter<T>(
  write: (draft: T) => Promise<unknown>,
  onState: (state: DraftState, error?: unknown) => void,
) {
  let pending: { value: T } | undefined;
  let flight: Promise<boolean> | undefined;

  async function drain() {
    while (pending) {
      const snapshot = pending;
      onState('saving');
      try {
        await write(snapshot.value);
      } catch (error) {
        onState('error', error);
        return false;
      }
      if (pending === snapshot) pending = undefined;
    }
    onState('saved');
    return true;
  }

  return {
    set(value: T) {
      pending = { value };
      if (!flight) onState('dirty');
    },
    isDirty: () => Boolean(pending),
    pending: () => pending?.value,
    async flush() {
      // Another caller may have enqueued a draft just as drain resolved.
      while (pending) {
        flight ??= drain().finally(() => { flight = undefined; });
        if (!await flight) return false;
      }
      return true;
    },
  };
}

type BeforeLeave = () => Promise<boolean>;
let beforeLeave: BeforeLeave | undefined;

export function guardStudioDraft(guard: BeforeLeave) {
  let decision: Promise<boolean> | undefined;
  const check = () => decision ??= guard().finally(() => { decision = undefined; });
  beforeLeave = check;
  return () => { if (beforeLeave === check) beforeLeave = undefined; };
}

export async function flushStudioDraft(): Promise<boolean> {
  return beforeLeave ? beforeLeave() : true;
}
