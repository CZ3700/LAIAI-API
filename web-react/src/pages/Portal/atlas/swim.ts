// World coordinates are measured in globe radii. Z increases towards the viewer.
const { sin, cos, hypot, PI } = Math;
export const bodyLength = .63;
export const frameSize = .8;
const joints = 60;
export const lap = 24;
const turn = 2 * PI;

// Choose the course once, not on every frame. The same route can be sampled
// at any time (including after a pause, a resize or a change of theme).
export function createRoute(seed = Math.random() * 0x100000000) {
  const phase = () => {
    seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
    return seed / 0x100000000 * turn;
  };
  return {
    drift: phase(), slope: phase(), tide: phase(), wave: phase(),
    depth: phase(), pace: phase(), beat: phase(),
    direction: phase() < PI ? 1 : -1,
    dive: phase() < PI ? 1 : -1,
  };
}

export type Route = ReturnType<typeof createRoute>;

type Point = { x: number; y: number; z: number };
type Joint = Point & { down: Point; side: Point };

// Integrate backwards along the tangent by fixed distances. Each joint reaches
// the bend after the one in front of it, including while the animal banks.
export function spine(seconds: number, route: Route): Joint[] {
  const t = seconds * turn / lap;
  // Incommensurate periods let the course drift between passes. The time
  // warp is monotone, so a change of pace never reverses the animal.
  const phase = t + .46 + .1 * sin(route.wave)
    + .17 * (sin(.86 * t + route.pace) - sin(route.pace))
    + .29 * (sin(.34 * t + route.tide) - sin(route.tide));
  const beat = 10 * t + route.beat + .33 * sin(2 * t + route.wave) + .7 * sin(.51 * t + route.slope);
  const { direction, dive } = route;
  let a = phase;
  // The initial broadside is in the open water south of the equator.
  // Vary the turning radius slowly. The cubic taper leaves the middle of
  // each pass alone and always draws the outer arc further inside the globe.
  const inset = .035 * (1 + sin(.263 * a + route.depth));
  let x = direction * (.60 * sin(a) + .042 * sin(.48 * a + route.drift) - inset * sin(a) ** 3);
  let y = .19 + .24 * cos(a) + .135 * sin(.384 * a + route.slope) * sin(a)
    + .074 * sin(.715 * a + route.tide) + .026 * sin(2.18 * a + route.wave);
  let z = dive * (.455 * cos(a) + .12 * sin(.71 * a + route.depth));
  const bones: Joint[] = [];
  const step = bodyLength / joints;
  for (let i = 0; i <= joints; i++) {
    const u = i / joints;
    const slope = .384 * a + route.slope;
    const sa = sin(a), ca = cos(a);
    const bend = .263 * a + route.depth;
    const insetSpeed = .035 * sa * sa * (.263 * cos(bend) * sa + 3 * (1 + sin(bend)) * ca);
    const vx = direction * (.60 * ca + .042 * .48 * cos(.48 * a + route.drift) - insetSpeed);
    const vy = -.24 * sa + .135 * (.384 * cos(slope) * sa + sin(slope) * ca)
      + .074 * .715 * cos(.715 * a + route.tide) + .026 * 2.18 * cos(2.18 * a + route.wave);
    const vz = dive * (-.455 * sa + .12 * .71 * cos(.71 * a + route.depth));
    const speed = hypot(vx, vy, vz);
    // Lateral body wave, with a quiet head and a flexible caudal peduncle.
    const heading = Math.atan2(vz, vx);
    const yaw = heading + (.022 + .46 * u * u) * sin(beat - 5.65 * u);
    const dx = cos(yaw), dz = sin(yaw);
    const pitch = vy / speed;
    const flat = Math.sqrt(1 - pitch * pitch);
    // Roll follows the course. The lateral tail beat should not roll the fork.
    const bank = -.38 * cos(heading) + .22 * sa + .045 * sin(beat - 2.6 * u);
    const c = cos(bank), s = sin(bank);
    bones.push({
      x, y, z,
      down: { x: -dx * pitch * c - dz * s, y: flat * c, z: -dz * pitch * c + dx * s },
      side: { x: dx * pitch * s - dz * c, y: -flat * s, z: dz * pitch * s + dx * c },
    });
    a -= step / speed;
    x -= dx * flat * step;
    y -= pitch * step;
    z -= dz * flat * step;
  }
  return bones;
}

// Bind each cross section and fin to the same spine. Texture coordinates remain
// attached to the skin as the silhouette bends and the far side comes into view.
type Vertex = { along: number; down: number; side: number; u: number; v: number };
export const vertices: Vertex[] = [];
export const triangles: number[] = [];
function grid(rows: number, cols: number, make: (i: number, t: number) => Vertex) {
  for (let i = 0; i <= rows; i++) {
    for (let j = 0; j <= cols; j++) {
      const n = vertices.length;
      vertices.push(make(i, j / cols));
      if (i && j) triangles.push(n, n - 1, n - cols - 2, n, n - cols - 2, n - cols - 1);
    }
  }
}

// Distance from the snout, vertical radius and half beam, in body lengths.
const sections = [
  [0, 0, 0], [.003,.012,.043], [.012,.026,.061], [.03,.039,.072],
  [.06,.052,.081], [.11,.067,.088], [.16,.076,.09], [.21,.082,.089],
  [.28,.087,.087], [.35,.086,.079], [.42,.081,.068], [.50,.071,.056],
  [.58,.055,.044], [.65,.041,.036], [.72,.029,.026], [.79,.019,.017],
  [.835,.016,.013], [.86,.014,.011], [.89,.002,.002],
];

grid(sections.length - 1, 28, (i, t) => {
  const [along, h, w] = sections[i];
  return { along, down: -cos(2 * PI * t) * h, side: sin(2 * PI * t) * w, u: along, v: t };
});

// Two curved edges meet at each fin tip. Fins use a separate band of the print.
function fin(start: number, end: number, tip: number, sweep: number, inset: number,
  down: number, height: number, side = 0, span = 0) {
  grid(12, 4, (i, t) => {
    const a = i / 12;
    const curve = 2 * a * (1 - a);
    const left = start * (1 - a) + tip * a - sweep * curve;
    const right = end * (1 - a) + tip * a - inset * curve;
    return {
      along: left + (right - left) * t, down: down + a * height,
      side: side + a * span, u: .91 + t * .08, v: a,
    };
  });
}
fin(.785, .896, 1, .021, .055, 0, -.184);
fin(.79, .896, .968, .016, .045, 0, .137);
fin(.389, .605, .579, .012, .08, -.048, -.16);
fin(.65, .756, .748, .02, .035, -.018, -.062);
fin(.683, .764, .755, .017, .038, .015, .052);
for (const side of [-1, 1]) {
  fin(.257, .405, .528, .032, -.012, .026, .078, side * .058, side * .199);
  fin(.53, .635, .638, .018, .02, .037, .033, side * .018, side * .067);
}

export function pose(seconds: number, out: Point[], route: Route) {
  const bones = spine(seconds, route);
  for (let i = 0; i < vertices.length; i++) {
    const v = vertices[i];
    const j = v.along * joints;
    const index = Math.min(joints - 1, Math.floor(j));
    const a = bones[index], b = bones[index + 1];
    const t = j - index;
    const point = out[i];
    const d = v.down * bodyLength, s = v.side * bodyLength;
    // Fixed component accesses keep this hot path inexpensive on every vertex.
    point.x = (a.x + a.down.x * d + a.side.x * s) * (1 - t) + (b.x + b.down.x * d + b.side.x * s) * t;
    point.y = (a.y + a.down.y * d + a.side.y * s) * (1 - t) + (b.y + b.down.y * d + b.side.y * s) * t;
    point.z = (a.z + a.down.z * d + a.side.z * s) * (1 - t) + (b.z + b.down.z * d + b.side.z * s) * t;
  }
  return bones[joints / 2];
}
