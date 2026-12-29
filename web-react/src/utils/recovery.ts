// A route can outlive its hashed chunk after a deployment. React, Vite and the
// browser can all report the same failure. Only reload if the guard persisted.
export function chunkFailure(error: unknown) {
  const message = error instanceof Error ? error.message : String(error ?? '');
  return /failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|unable to preload CSS for/i.test(message);
}

type Browser = Pick<Window, 'navigator' | 'location' | 'sessionStorage'>;

export function recoverRoute(error: unknown, page: Browser = window) {
  if (!chunkFailure(error) || page.navigator.onLine === false) return false;
  const key = 'laiai:route-recovery';
  try {
    if (page.sessionStorage.getItem(key) === page.location.pathname) return false;
    page.sessionStorage.setItem(key, page.location.pathname);
    if (page.sessionStorage.getItem(key) !== page.location.pathname) return false;
    page.location.reload();
    return true;
  } catch {
    return false;
  }
}
