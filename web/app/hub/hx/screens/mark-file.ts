/** The most the hub takes for the logo's address (internal/hub/orgs/links.go markMax). */
const MARK_MAX = 64 * 1024;

/** The sides tried in turn: a picture with much detail may not fit at the first. */
const SIDES = [192, 128, 96, 64];

/** Where a picture of w×h goes in a square of side: whole, in the middle, never cropped. A picture of no size (an SVG
 *  that names none) fills the square. */
export const fitSquare = (w: number, h: number, side: number) => {
  if (!(w > 0 && h > 0)) return { x: 0, y: 0, w: side, h: side };
  const k = side / Math.max(w, h);
  return { x: (side - w * k) / 2, y: (side - h * k) / 2, w: w * k, h: h * k };
};

/** The picked picture as a square PNG in a data: address; rejects what the browser cannot draw. */
export const markOfFile = async (file: File): Promise<string> => {
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    img.src = url;
    await img.decode();
    for (const side of SIDES) {
      const canvas = document.createElement('canvas');
      canvas.width = side;
      canvas.height = side;
      const ctx = canvas.getContext('2d');
      if (!ctx) throw new Error('no canvas');
      const at = fitSquare(img.naturalWidth, img.naturalHeight, side);
      ctx.imageSmoothingQuality = 'high';
      ctx.drawImage(img, at.x, at.y, at.w, at.h);
      const out = canvas.toDataURL('image/png');
      if (out.length <= MARK_MAX) return out;
    }
    throw new Error('the picture is too detailed');
  } finally {
    URL.revokeObjectURL(url);
  }
};
