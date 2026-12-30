import type { PlaygroundModel } from '../../components/scheme/types';
import { imageTool } from '../services/mediaPayload.ts';

export type EditorTool = 'move' | 'prompt' | 'mark' | 'fill' | 'erase' | 'crop_expand'
  | 'upscale' | 'interactive' | 'split_layers' | 'remove_bg';

export function editorModels(models: PlaygroundModel[], tool: EditorTool) {
  const kind = ({ upscale: 'enhance', remove_bg: 'remove_bg' } as Partial<Record<EditorTool, string>>)[tool] || 'generate';
  return models.filter(model => {
    if (imageTool(model) !== kind) return false;
    if (tool === 'split_layers') return model.params?.some(param => param.key === 'auto_split_layers');
    return kind !== 'generate' || model.max_reference_images !== 0 || model.endpoint?.endsWith('/edits');
  }).sort((a, b) => Number(!!b.endpoint?.endsWith('/edits')) - Number(!!a.endpoint?.endsWith('/edits')));
}

export type CanvasTab = {
  id: number;
  title: string;
  history: Frame[];
  index: number;
};

export function exportName(tab: Pick<CanvasTab, 'title' | 'id'>, frame: Pick<Frame, 'width' | 'height'>) {
  const source = tab.title.replace(/\.[^.]*$/, '').replace(/^\d+x\d+-/, '') || 'canvas-' + tab.id;
  // Leave room for the dimensions and extension even with four-byte characters.
  const stem = Array.from(source).slice(0, 56).join('');
  const name = frame.width + 'x' + frame.height + '-' + stem;
  return name + (tab.title === name + '.png' ? '-2.png' : '.png');
}

export function appendFrame(tab: CanvasTab, frame: Frame): CanvasTab {
  const history = [...tab.history.slice(0, tab.index + 1), frame].slice(-25);
  return { ...tab, history, index: history.length - 1 };
}

export type Mark = {
  points: [number, number][];
  width: number;
  color: string;
  shape: 'brush' | 'rect';
};

export type Frame = {
  source: HTMLImageElement | null;
  width: number;
  height: number;
  background: string;
  marks: Mark[];
};

// Marks remain separate from pixels. Inpainting receives the original image
// plus a transparent PNG mask instead of a screenshot of the colored strokes.
export function paint(canvas: HTMLCanvasElement, frame: Frame, layer: 'image' | 'marks' | 'mask', draft?: Mark) {
  const ctx = canvas.getContext('2d');
  if (!ctx) throw new Error();
  if (canvas.width !== frame.width) canvas.width = frame.width;
  if (canvas.height !== frame.height) canvas.height = frame.height;
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  ctx.save();
  if (layer === 'mask') {
    ctx.fillStyle = '#fff';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.globalCompositeOperation = 'destination-out';
  } else {
    if (frame.background !== 'transparent') {
      ctx.fillStyle = frame.background;
      ctx.fillRect(0, 0, canvas.width, canvas.height);
    }
    if (frame.source) ctx.drawImage(frame.source, 0, 0);
  }
  if (layer !== 'image') {
    ctx.lineCap = 'round';
    ctx.lineJoin = 'round';
    for (const stroke of draft ? [...frame.marks, draft] : frame.marks) {
      const [x, y] = stroke.points[0];
      const [x2, y2] = stroke.points[stroke.points.length - 1];
      ctx.strokeStyle = stroke.color;
      ctx.fillStyle = stroke.color;
      ctx.lineWidth = stroke.width;
      if (stroke.shape === 'rect') {
        if (layer === 'mask') ctx.fillRect(x, y, x2 - x, y2 - y);
        else {
          ctx.lineWidth = Math.max(2, stroke.width / 6);
          ctx.strokeRect(x, y, x2 - x, y2 - y);
        }
      } else {
        ctx.beginPath();
        ctx.moveTo(x, y);
        ctx.lineTo(x + .01, y + .01);
        for (const point of stroke.points) ctx.lineTo(...point);
        ctx.stroke();
      }
    }
  }
  ctx.restore();
}

export function toPng(canvas: HTMLCanvasElement) {
  return new Promise<Blob>((resolve, reject) => canvas.toBlob(blob => blob ? resolve(blob) : reject(new Error()), 'image/png'));
}

export function makeImage(url: string) {
  return new Promise<HTMLImageElement>((resolve, reject) => {
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error());
    img.src = url;
  });
}

export function fileUrl(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(new Error());
    reader.readAsDataURL(blob);
  });
}

export function imageFrame(source: HTMLImageElement): Frame {
  return { width: source.naturalWidth, height: source.naturalHeight, source, background: 'transparent', marks: [] };
}
