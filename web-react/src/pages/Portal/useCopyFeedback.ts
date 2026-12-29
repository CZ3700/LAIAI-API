import { useEffect, useRef, useState } from 'react';

export function useCopyFeedback() {
  const [feedback, setFeedback] = useState<{ key: string; success: boolean } | null>(null);
  const timeout = useRef<number>(0);
  const attempt = useRef(0);
  function reset() {
    attempt.current++;
    window.clearTimeout(timeout.current);
  }
  useEffect(() => reset, []);

  async function copyValue(key: string, value: string) {
    reset();
    const id = attempt.current;
    let success = false;
    try {
      await navigator.clipboard.writeText(value);
      success = true;
    } catch {
      // Clipboard access may be denied or unavailable on a non-secure origin.
    }
    if (id !== attempt.current) return;
    setFeedback({ key, success });
    timeout.current = window.setTimeout(() => setFeedback(null), success ? 1700 : 4000);
  }

  return { feedback, copyValue };
}
