// The API defaults to global statistics for staff. The console they opened
// determines which figures they expect, including when following a deep link.
export function dashboardScope(adminBase = ''): Record<string, string> {
  return adminBase ? {} : { scope: 'self' };
}
