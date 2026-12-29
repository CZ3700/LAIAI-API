import { frameSize, pose, triangles, vertices, type Route } from './swim.ts';

// The ink plate is wrapped around the animal, so spots and gills follow the turn.
const tw = 1024, th = 512;
function pattern(dark: boolean) {
  const plate = document.createElement('canvas');
  plate.width = tw;
  plate.height = th;
  const pen = plate.getContext('2d')!;
  const tone = pen.createLinearGradient(0, 0, 0, th);
  // Night is a positive print. Keep the mantle darker than the belly and
  // reserve the brightest tones for the pale markings and the fin edges.
  const ramp = dark
    ? [[0,111],[.065,86],[.19,58],[.25,43],[.294,36],[.32,74],[.355,168],[.407,194],[.5,127]]
    : [[0,152],[.16,177],[.25,162],[.31,122],[.345,68],[.5,34]];
  for (const [stop, grey] of ramp) {
    const color = 'rgb(' + [grey,grey,grey].join(',') + ')';
    tone.addColorStop(stop, color);
    tone.addColorStop(1 - stop, color);
  }
  pen.fillStyle = tone;
  pen.fillRect(0,0,tw,th);
  if (dark) {
    const fin = pen.createLinearGradient(tw * .91, 0, tw * .99, 0);
    fin.addColorStop(0, '#ececec');
    fin.addColorStop(.13, '#8b8b8b');
    fin.addColorStop(.38, '#565656');
    fin.addColorStop(.82, '#303030');
    fin.addColorStop(1, '#adadad');
    pen.fillStyle = fin;
  } else {
    pen.fillStyle = '#979797';
  }
  pen.fillRect(919,0,105,th);
  pen.fillStyle = dark ? '#ffffff20' : '#0005';
  pen.font = 'bold 15px monospace';
  const glyphs = 'W#8%8#@%MM#%&#88#%@WW%&8M#@%#8#W#'.repeat(5);
  for (let y = 0; y < th + 12; y += 12) pen.fillText(glyphs.slice(y % 31),0,y);

  for (const sign of [-1,1]) {
    pen.save();
    if (sign < 0) { pen.translate(0,th); pen.scale(1,-1); }
    pen.fillStyle = dark ? '#fafafa' : '#111';
    // Pale bars and irregular rows of spots on the dark mantle.
    for (let i = 0; i < 34; i++) {
      const x = 19 + i * 26;
      if (i % 3 === 2) {
        pen.strokeStyle = dark ? '#fff5' : '#1117';
        pen.lineWidth = 3;
        pen.beginPath();
        pen.moveTo(x - 10, 0);
        pen.quadraticCurveTo(x - 18, 74, x - 10, 151);
        pen.stroke();
      }
      for (let j = 0; j < 7; j++) {
        pen.beginPath();
        pen.arc(x + 4 * Math.sin(2 * i + 3 * j), 7 + j * 24 + 4 * Math.cos(i + 4 * j),
          (dark ? 6.8 : 6) + 1.4 * Math.cos(8 * i + j), 0, Math.PI * 2);
        pen.fill();
      }
    }
    pen.fillStyle = dark ? '#060606' : '#fff';
    pen.strokeStyle = dark ? '#eee' : '#111';
    pen.lineWidth = 3;
    pen.beginPath();
    pen.arc(68,122,8,0,Math.PI * 2);
    pen.fill();
    pen.stroke();
    pen.strokeStyle = dark ? '#080808' : '#eee';
    pen.lineWidth = 5;
    for (let i = 0; i < 5; i++) {
      const x = 188 + 15 * i;
      pen.beginPath();
      pen.moveTo(x, 114 + i);
      pen.quadraticCurveTo(x - 12,147,x,172 - i);
      pen.stroke();
    }
    pen.beginPath();
    pen.moveTo(0, 198);
    pen.quadraticCurveTo(16,150,60,148);
    pen.stroke();
    pen.restore();
  }
  return pen.getImageData(0,0,tw,th).data;
}

const side = 416;
const scale = side / frameSize;
export function createSharkRaster(dark: boolean, route: Route, texture: Uint8ClampedArray, pixels: Uint8ClampedArray) {
  const depth = new Float32Array(side * side);
  const tones = new Uint8Array(side * side);
  const points = vertices.map(() => ({ x: 0, y: 0, z: 0 }));
  const paper = dark ? [24,25,22] : [248,247,242];
  const ink = dark ? [243,241,232] : [32,34,29];

  // Rasterize just the small fish, not the full globe. Depth testing keeps
  // both fins, snout and tail in order even when looking straight down the body.
  function triangle(i: number, j: number, k: number) {
    const a = points[i], b = points[j], c = points[k];
    const bx = b.x - a.x, by = b.y - a.y, cx = c.x - a.x, cy = c.y - a.y;
    const area = bx * cy - by * cx;
    if (Math.abs(area) < .001) return;
    const x0 = Math.ceil(Math.min(a.x,b.x,c.x)), x1 = Math.max(a.x,b.x,c.x);
    const y0 = Math.ceil(Math.min(a.y,b.y,c.y)), y1 = Math.max(a.y,b.y,c.y);
    const p = vertices[i], q = vertices[j], r = vertices[k];
    for (let y = y0; y <= y1; y++) {
      for (let x = x0; x <= x1; x++) {
        const v = ((x - a.x) * cy - (y - a.y) * cx) / area;
        if (v < 0 || v > 1) continue;
        const w = ((y - a.y) * bx - (x - a.x) * by) / area;
        const u = 1 - v - w;
        if (w < 0 || u < 0) continue;
        const at = y * side + x;
        const z = u * a.z + v * b.z + w * c.z;
        if (z <= depth[at]) continue;
        depth[at] = z;
        // Interpolate the original ink plate so a small movement cannot
        // switch a gill or spot abruptly between adjacent texels.
        const tx = (u * p.u + v * q.u + w * r.u) * (tw - 1);
        const ty = (u * p.v + v * q.v + w * r.v) * (th - 1);
        const ix = Math.min(tw - 2, Math.floor(tx)), iy = Math.min(th - 2, Math.floor(ty));
        const fx = tx - ix, fy = ty - iy;
        const top = (iy * tw + ix) * 4, bottom = top + 4 * tw;
        const aTone = texture[top] * (1 - fx) + texture[top + 4] * fx;
        const bTone = texture[bottom] * (1 - fx) + texture[bottom + 4] * fx;
        tones[at] = aTone * (1 - fy) + bTone * fy;
      }
    }
  }

  // Neighbouring visible depths yield a screen-space normal. A fixed light
  // from the upper left sweeps across the flanks as the shark rolls. The
  // depth discontinuity at an overlapping fin also catches a thin highlight.
  function nightShade(at: number, tone: number) {
    const nx = (depth[at - 1] - depth[at + 1]) * scale * .5;
    const ny = (depth[at - side] - depth[at + side]) * scale * .5;
    if (!Number.isFinite(nx + ny)) return .56 + .35 * tone;
    const facing = 1 / Math.sqrt(1 + nx * nx + ny * ny);
    const diffuse = Math.max(0, (.46 - .46 * nx - .75 * ny) * facing);
    const rim = 1 - facing;
    // The half-vector between the light and the viewer gives the rounded
    // mantle a broad reflection. Keep its strength low on the pale markings.
    const half = Math.max(0, (.857 - .270 * nx - .44 * ny) * facing);
    const square = half * half, fourth = square * square;
    const sheen = fourth * fourth * fourth;
    const base = tone * (.62 + (.50 - .09 * tone) * diffuse);
    return Math.min(1, base + (1 - tone) * .23 * sheen + (1 - .4 * tone) * .35 * rim * rim);
  }

  return (time: number) => {
    const center = pose(time, points, route);
    let top = side, bottom = 0, left = side, right = 0;
    for (const p of points) {
      p.x = (p.x - center.x) * scale + side / 2;
      p.y = (p.y - center.y) * scale + side / 2;
      left = Math.min(left, p.x);
      right = Math.max(right, p.x);
      top = Math.min(top, p.y);
      bottom = Math.max(bottom, p.y);
    }
    depth.fill(-Infinity);
    pixels.fill(0);
    for (let i = 0; i < triangles.length; i += 3) {
      triangle(triangles[i], triangles[i+1], triangles[i+2]);
    }
    // Only shade the current silhouette's bounds, especially small in a turn.
    for (let y = Math.ceil(top); y <= bottom; y++) {
      const row = y * side;
      for (let at = row + Math.ceil(left); at <= row + right; at++) {
        if (depth[at] === -Infinity) continue;
        const tone = tones[at] / 255;
        const shade = dark ? nightShade(at, tone) : tone;
        for (let m = 0; m < 3; m++) {
          pixels[4 * at + m] = paper[m] + shade * (ink[m] - paper[m]);
        }
        pixels[4 * at + 3] = 255;
      }
    }
    return center;
  };
}

export function createShark(dark: boolean, route: Route) {
  const image = document.createElement('canvas');
  image.width = image.height = side;
  const surface = image.getContext('2d')!;
  const pixels = surface.createImageData(side, side);
  const raster = createSharkRaster(dark, route, pattern(dark), pixels.data);
  let sample: { time: number; center: ReturnType<typeof raster> } | undefined;

  return (ctx: CanvasRenderingContext2D, radius: number, time: number) => {
    // Dragging a paused globe and resizing only reposition the existing print.
    if (sample?.time !== time) {
      sample = { time, center: raster(time) };
      surface.putImageData(pixels, 0, 0);
    }
    const { center } = sample;
    const size = radius * frameSize;
    // Separate the silhouette from densely printed land as it crosses the map.
    ctx.shadowColor = dark ? '#181916' : '#f8f7f2';
    ctx.shadowBlur = radius * (dark ? .021 : .015) * ctx.getTransform().a;
    ctx.globalAlpha = dark ? .99 : .95;
    ctx.drawImage(image, center.x * radius - size / 2, center.y * radius - size / 2, size, size);
  };
}
