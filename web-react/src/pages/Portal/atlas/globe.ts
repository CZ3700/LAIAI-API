import { createShark } from './whaleShark.ts';
import type { Route } from './swim';
import { coast } from './coast.ts';
import { columns, rows, project, terrain } from './projection.ts';

const land = terrain(coast);

// Rebuild the projected grid and glyph cache only when the stage changes size.
// Each frame rotates the geographic sample and the corresponding stream of IDs.
function engrave(size: number, ink: string, ids: string) {
  const step = Math.max(3.45, size / 144);
  const radius = size * .354;
  const half = size / 2;
  const cells: {
    x: number; y: number; row: number; lon: number; offset: number;
    shadow: number; shade: number; parallel: boolean;
  }[] = [];
  const sheet = document.createElement('canvas');
  const run = [...new Set(Array.from(ids))];
  const cell = 24;
  sheet.width = cell * Math.min(64,run.length);
  sheet.height = cell * Math.ceil(run.length/64);
  const stamps = sheet.getContext('2d')!;
  stamps.font = 'bold 22px monospace';
  stamps.textAlign = 'center';
  stamps.textBaseline = 'middle';
  stamps.fillStyle = ink;
  run.forEach((char, i) => stamps.fillText(char, i%64*cell+12,Math.floor(i/64)*cell+12));
  const sequence = Array.from(ids, c => run.indexOf(c));
  const limit = Math.floor(radius/step);
  for (let row = -limit; row <= limit; row++) {
    for (let col = -limit; col <= limit; col++) {
      const x = col * step, y = row * step;
      const p = project(x/radius,y/radius);
      if (!p) continue;
      const offset = Math.min(rows-1,Math.floor(2*p.lat)) * columns;
      const shadow = (1-p.z)**2 * .42 + Math.max(0,(x+.85*y)/radius)*.19;
      cells.push({x:x+half,y:y+half, lon:2*p.lon,offset,shadow,
        shade:.62+shadow*.8+.18*Math.sin(row*533+col*73),
        parallel: p.lat%15<.8, row});
    }
  }

  return (ctx: CanvasRenderingContext2D, longitude: number) => {
    const shift = ((longitude*2)%columns+columns)%columns;
    ctx.fillStyle = ink;
    for (const c of cells) {
      const u = (c.lon + shift) % columns;
      const ground = land[c.offset+Math.floor(u)];
      if (ground) {
        const glyph = sequence[(Math.floor(u*.64)+(c.row+limit)*37)%sequence.length];
        ctx.globalAlpha = Math.min(1,c.shade);
        ctx.drawImage(sheet, glyph%64*cell, Math.floor(glyph/64)*cell,cell,cell,
          c.x-step*.75, c.y-step*.75, step*1.5,step*1.5);
      } else {
        const d = step * (.17 + c.shadow*.38);
        ctx.globalAlpha = .13 + c.shadow*.91 + (c.parallel || u%30<1 ? .28 : 0);
        ctx.fillRect(c.x-d*.5,c.y-d*.5,d,d);
      }
    }
    ctx.globalAlpha = 1;
  };
}

function createRotation() {
  let longitude = 71, last = 0, start: number | undefined;
  let momentum = 0, movedAt = 0;
  return {
    at(time: number) {
      if (start === undefined) {
        const elapsed = time - last;
        const decay = Math.exp(-elapsed * 3.8);
        longitude += elapsed * 1.45 + momentum * (1 - decay) / 3.8;
        momentum *= decay;
      }
      last = time;
      return longitude;
    },
    begin(x: number, now: number) { start = x; movedAt = now; momentum = 0; },
    move(x: number, now: number, size: number) {
      if (start === undefined || !size) return;
      const delta = (start - x) * 200 / size;
      const velocity = delta * 1000 / Math.max(8, now - movedAt);
      longitude += delta;
      momentum = .54 * momentum + .46 * Math.max(-250, Math.min(250, velocity));
      movedAt = now;
      start = x;
    },
    end(now: number) {
      if (now - movedAt > 80) momentum = 0;
      start = undefined;
    },
  };
}

// Atlas keeps a single route per mount but recreates its print after a theme
// or model change. Preserve the drag angle without retaining an unmounted globe.
const rotations = new WeakMap<Route, ReturnType<typeof createRotation>>();
export function globeRotation(route: Route) {
  let rotation = rotations.get(route);
  if (!rotation) {
    rotation = createRotation();
    rotations.set(route, rotation);
  }
  return rotation;
}

export function createGlobe(ids: string, dark: boolean, route: Route) {
  const ink = dark ? '#f3f1e8' : '#20221d';
  const rotation = globeRotation(route);
  let swim: ReturnType<typeof createShark> | undefined;
  let size = 0;
  let print: ReturnType<typeof engrave>;

  return {
    draw(ctx: CanvasRenderingContext2D, width: number, _height: number, time: number) {
      if (width !== size) {
        size = width;
        print = engrave(size, ink, ids);
      }
      print(ctx, rotation.at(time));
      ctx.save();
      ctx.translate(size / 2, size / 2);
      const radius = size * .354;
      ctx.beginPath();
      ctx.arc(0, 0, radius, 0, Math.PI * 2);
      ctx.clip();
      swim ??= createShark(dark, route);
      swim(ctx, radius, time);
      ctx.restore();
    },
    begin: rotation.begin,
    move(x: number, now: number) { rotation.move(x, now, size); },
    end: rotation.end,
  };
}
