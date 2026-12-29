// A half-degree grid. Longitude wraps at the date line, latitude at the poles.
export const columns = 720;
export const rows = 360;
const degrees = Math.PI / 180;

export function terrain(spans: number[][]) {
  const mask = new Uint8Array(columns * rows);
  spans.forEach((row, y) => {
    for (let i = 0; i < row.length; i += 2) {
      mask.fill(1, y * columns + row[i], y * columns + row[i + 1]);
    }
  });
  return mask;
}

// Inverse orthographic projection. The camera is 22 degrees north of the equator.
const tilt = 22 * degrees;
export function project(x: number, y: number) {
  const depth = 1 - x*x - y*y;
  if (depth < 0) return null;
  const z = Math.sqrt(depth);
  const north = z * Math.sin(tilt) - y * Math.cos(tilt);
  const forward = z * Math.cos(tilt) + y * Math.sin(tilt);
  return {
    lon: Math.atan2(x, forward) / degrees + 180,
    lat: 90 - Math.asin(Math.max(-1, Math.min(1, north))) / degrees,
    z,
  };
}

export function waypoint(index: number, count: number) {
  const angle = Math.PI * 2 * index / count - Math.PI * .24;
  const tilt = -28 * degrees;
  const x = 49.8 * Math.cos(angle);
  const y = 39.6 * Math.sin(angle);
  return {
    left: 50 + x * Math.cos(tilt) - y * Math.sin(tilt),
    top: 50 + x * Math.sin(tilt) + y * Math.cos(tilt),
  };
}
