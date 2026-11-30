// genappicon — генератор иконки exe (assets/app.ico): ракета на тёмном
// значке в цветах приложения. Чистый Node без зависимостей (node:zlib).
//
//   node scripts/genappicon.mjs assets/app.ico [--preview-dir <dir>]
//
// .ico содержит 16/24/32/48/64/128 (DIB) и 256 (PNG). Иконка НЕ лежит в
// icons/ — та папка целиком встраивается в exe через go:embed (trayui.go).
// В exe иконку встраивает go-winres на этапе CI вместе с версией из тега.
import { deflateSync } from "node:zlib";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";

const out = process.argv[2] || "assets/app.ico";
const previewArg = process.argv.indexOf("--preview-dir");
const previewDir = previewArg > -1 ? process.argv[previewArg + 1] : null;

// ── палитра приложения (как на лендинге и в дашборде) ───────────────────
const C = {
  badge: [18, 20, 27],      // #14141b — значок
  body: [52, 211, 153],     // #34d399 — корпус ракеты (ok)
  fin: [251, 191, 36],      // #fbbf24 — плавники (warn)
  flame: [251, 146, 60],    // #fb923c — факел
  window: [238, 247, 242],  // #eef7f2 — иллюминатор
};

// ── геометрия: единичный квадрат, y вверх ───────────────────────────────
// Ракета рисуется вертикально в локальных координатах (u вправо, v вверх),
// затем поворачивается на −45° (нос — в правый верхний угол) и масштабируется.
const SCALE = 1.18;
const COS = Math.SQRT1_2, SIN = -Math.SQRT1_2; // поворот на −45°
const toLocal = (x, y) => {
  const dx = (x - 0.5) * SCALE, dy = (y - 0.5) * SCALE;
  return { u: dx * COS - dy * SIN, v: dx * SIN + dy * COS };
};

// SDF скруглённого прямоугольника значка: <0 внутри
function badgeSDF(x, y) {
  const inset = 0.018, r = 0.22;
  const hx = 0.5 - inset - r, hy = 0.5 - inset - r;
  const qx = Math.abs(x - 0.5) - hx, qy = Math.abs(y - 0.5) - hy;
  const ox = Math.max(qx, 0), oy = Math.max(qy, 0);
  return Math.hypot(ox, oy) + Math.min(Math.max(qx, qy), 0) - r;
}
// SDF скруглённого прямоугольника с центром (cu,cv) и полуосями (hx,hy)
function rboxSDF(u, v, cu, cv, hx, hy, r) {
  const qx = Math.abs(u - cu) - (hx - r), qy = Math.abs(v - cv) - (hy - r);
  return Math.hypot(Math.max(qx, 0), Math.max(qy, 0)) + Math.min(Math.max(qx, qy), 0) - r;
}
// SDF круга
function circleSDF(u, v, cu, cv, r) {
  return Math.hypot(u - cu, v - cv) - r;
}
// точка внутри треугольника (знаковые площади всех рёбер одного знака)
function inTri(u, v, x1, y1, x2, y2, x3, y3) {
  const s = (ax, ay, bx, by, cx, cy) => (bx - ax) * (cy - ay) - (by - ay) * (cx - ax);
  const d1 = s(u, v, x1, y1, x2, y2), d2 = s(u, v, x2, y2, x3, y3), d3 = s(u, v, x3, y3, x1, y1);
  const neg = d1 < 0 || d2 < 0 || d3 < 0, pos = d1 > 0 || d2 > 0 || d3 > 0;
  return !(neg && pos);
}

// цвет сэмпла: null — прозрачный фон, иначе [r,g,b]
function sample(x, y) {
  if (badgeSDF(x, y) >= 0) return null;
  const { u, v } = toLocal(x, y);
  if (circleSDF(u, v, 0, 0.03, 0.042) <= 0) return C.window;              // иллюминатор
  if (rboxSDF(u, v, 0, -0.0475, 0.078, 0.1075, 0.05) <= 0) return C.body; // корпус
  if (inTri(u, v, -0.078, 0, 0.078, 0, 0, 0.245)) return C.body;          // носовой конус
  if (inTri(u, v, 0.076, -0.02, 0.205, -0.20, 0.076, -0.175)) return C.fin;  // правый плавник
  if (inTri(u, v, -0.076, -0.02, -0.205, -0.20, -0.076, -0.175)) return C.fin;
  if (inTri(u, v, -0.05, -0.158, 0.05, -0.158, 0, -0.36)) return C.flame; // факел
  return C.badge;
}

function render(S) {
  const px = new Uint8Array(S * S * 4);
  const ss = S >= 48 ? 3 : 4; // мелкие размеры — плотнее сглаживание
  for (let py = 0; py < S; py++) {
    for (let pxi = 0; pxi < S; pxi++) {
      let r = 0, g = 0, b = 0, a = 0;
      for (let sy = 0; sy < ss; sy++) {
        for (let sx = 0; sx < ss; sx++) {
          const x = (pxi + (sx + 0.5) / ss) / S;
          const y = 1 - (py + (sy + 0.5) / ss) / S; // y вверх
          const c = sample(x, y);
          if (c) { r += c[0]; g += c[1]; b += c[2]; a += 255; }
        }
      }
      const n = ss * ss, off = (py * S + pxi) * 4;
      if (a > 0) {
        const k = 255 / a; // цвет усредняется только по накрытым сэмплам
        px[off] = Math.round(r * k); px[off + 1] = Math.round(g * k);
        px[off + 2] = Math.round(b * k); px[off + 3] = Math.round(a / n);
      }
    }
  }
  return px;
}

// ── PNG (RGBA, фильтр 0) ────────────────────────────────────────────────
const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();
function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}
function pngChunk(type, data) {
  const out = Buffer.alloc(8 + data.length + 4);
  out.writeUInt32BE(data.length, 0);
  out.write(type, 4, "ascii");
  data.copy(out, 8);
  out.writeUInt32BE(crc32(out.subarray(4, 8 + data.length)), 8 + data.length);
  return out;
}
function encodePNG(px, S) {
  const raw = Buffer.alloc((S * 4 + 1) * S);
  for (let y = 0; y < S; y++) {
    raw[y * (S * 4 + 1)] = 0; // фильтр None
    Buffer.from(px.buffer, y * S * 4, S * 4).copy(raw, y * (S * 4 + 1) + 1);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(S, 0); ihdr.writeUInt32BE(S, 4);
  ihdr[8] = 8; ihdr[9] = 6; // 8 бит, RGBA
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", deflateSync(raw, { level: 9 })),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

// ── DIB-запись .ico (32 bpp, снизу вверх, BGRA + AND-маска) ─────────────
function encodeDIB(px, S) {
  const maskRow = Math.ceil(S / 32) * 4;
  const bmp = Buffer.alloc(40 + S * S * 4 + maskRow * S);
  bmp.writeUInt32LE(40, 0);
  bmp.writeUInt32LE(S, 4);
  bmp.writeUInt32LE(S * 2, 8); // высота с маской
  bmp.writeUInt16LE(1, 12);
  bmp.writeUInt16LE(32, 14);
  bmp.writeUInt32LE(S * S * 4 + maskRow * S, 20);
  let off = 40;
  for (let y = S - 1; y >= 0; y--) {
    for (let x = 0; x < S; x++) {
      const i = (y * S + x) * 4;
      bmp[off] = px[i + 2]; bmp[off + 1] = px[i + 1]; bmp[off + 2] = px[i]; bmp[off + 3] = px[i + 3];
      off += 4;
    }
  }
  for (let y = S - 1; y >= 0; y--) { // маска: 1 = прозрачный пиксель
    const rowStart = 40 + S * S * 4 + (S - 1 - y) * maskRow;
    for (let x = 0; x < S; x++) {
      if (px[(y * S + x) * 4 + 3] === 0) bmp[rowStart + (x >> 3)] |= 0x80 >> (x & 7);
    }
  }
  return bmp;
}

function encodeICO(sizes) {
  const imgs = sizes.map((S) => {
    const px = render(S);
    const data = S === 256 ? encodePNG(px, S) : encodeDIB(px, S);
    return { S, data, png: S === 256 };
  });
  const head = Buffer.alloc(6 + imgs.length * 16);
  head.writeUInt16LE(0, 0);
  head.writeUInt16LE(1, 2);
  head.writeUInt16LE(imgs.length, 4);
  let off = 6, dataOff = head.length;
  for (const im of imgs) {
    head[off] = im.S === 256 ? 0 : im.S;
    head[off + 1] = im.S === 256 ? 0 : im.S;
    head.writeUInt16LE(1, off + 4);
    head.writeUInt16LE(im.png ? 32 : 32, off + 6);
    head.writeUInt32LE(im.data.length, off + 8);
    head.writeUInt32LE(dataOff, off + 12);
    dataOff += im.data.length;
    off += 16;
  }
  return Buffer.concat([head, ...imgs.map((im) => im.data)]);
}

mkdirSync(dirname(out), { recursive: true });
const SIZES = [16, 24, 32, 48, 64, 128, 256];
writeFileSync(out, encodeICO(SIZES));
console.log("written", out, "(" + SIZES.join(", ") + ")");

if (previewDir) {
  mkdirSync(previewDir, { recursive: true });
  for (const S of [256, 48, 32, 16]) writeFileSync(join(previewDir, `app-${S}.png`), encodePNG(render(S), S));
  console.log("previews in", previewDir);
}
