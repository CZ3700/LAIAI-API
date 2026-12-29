// Work with already localized strings. Reformatting the instants here can
// silently switch back to the browser's time zone.
export function rangeLines(start: string, end: string): [string, string] {
  const stamp = /^(\d{4}-\d\d-\d\d) (\d\d:\d\d:\d\d)(.*)$/;
  const a = start.match(stamp);
  const b = end.match(stamp);
  if (!a || !b || a[1] !== b[1] || a[3] !== b[3]) return [start, end];
  return [a[1] + a[3], a[2] + ' – ' + b[2]];
}
