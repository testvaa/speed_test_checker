package main

// Мини-график последних замеров для тоста: площадь и линия скачивания,
// линия отдачи, точка на последнем замере. Рисуется на чистом Go
// (сглаживание по расстоянию до отрезка), фон прозрачный — читается и в
// тёмной, и в светлой теме уведомлений. Кривая монотонная (Fritsch–Carlson),
// как на графике панели.

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

var (
	sparkDown = [3]float64{0x1F, 0xBF, 0x84} // изумрудный: виден на тёмном и светлом
	sparkUp   = [3]float64{0x4F, 0x9B, 0xF8}
)

// sparkCanvas — холст с премультиплицированным RGBA во float.
type sparkCanvas struct {
	w, h int
	px   []float64 // r,g,b,a × w×h, премультиплицировано
}

func newSparkCanvas(w, h int) *sparkCanvas {
	return &sparkCanvas{w: w, h: h, px: make([]float64, w*h*4)}
}

// blend кладёт цвет c с непрозрачностью a поверх пикселя (оператор over).
func (c *sparkCanvas) blend(x, y int, col [3]float64, a float64) {
	if x < 0 || y < 0 || x >= c.w || y >= c.h || a <= 0 {
		return
	}
	if a > 1 {
		a = 1
	}
	i := (y*c.w + x) * 4
	k := 1 - a
	c.px[i] = col[0]*a + c.px[i]*k
	c.px[i+1] = col[1]*a + c.px[i+1]*k
	c.px[i+2] = col[2]*a + c.px[i+2]*k
	c.px[i+3] = a + c.px[i+3]*k
}

func (c *sparkCanvas) png() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
	for i := 0; i < c.w*c.h; i++ {
		a := c.px[i*4+3]
		if a <= 0 {
			continue
		}
		img.Pix[i*4] = uint8(math.Min(255, c.px[i*4]/a+.5))
		img.Pix[i*4+1] = uint8(math.Min(255, c.px[i*4+1]/a+.5))
		img.Pix[i*4+2] = uint8(math.Min(255, c.px[i*4+2]/a+.5))
		img.Pix[i*4+3] = uint8(math.Min(255, a*255+.5))
	}
	var b bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes()
}

// monoCurve — плотная ломаная по монотонной кубической кривой через точки
// с равным шагом по x (steps отрезков на интервал).
func monoCurve(xs, ys []float64, steps int) [][2]float64 {
	n := len(ys)
	if n < 2 {
		return nil
	}
	m := make([]float64, n-1)
	for i := range m {
		m[i] = (ys[i+1] - ys[i]) / (xs[i+1] - xs[i])
	}
	t := make([]float64, n)
	t[0], t[n-1] = m[0], m[n-2]
	for i := 1; i < n-1; i++ {
		if m[i-1]*m[i] > 0 {
			t[i] = (m[i-1] + m[i]) / 2
		}
	}
	for i := 0; i < n-1; i++ {
		if m[i] == 0 {
			t[i], t[i+1] = 0, 0
			continue
		}
		a, b := t[i]/m[i], t[i+1]/m[i]
		if q := a*a + b*b; q > 9 {
			k := 3 / math.Sqrt(q)
			t[i], t[i+1] = k*a*m[i], k*b*m[i]
		}
	}
	out := make([][2]float64, 0, (n-1)*steps+1)
	for i := 0; i < n-1; i++ {
		h := xs[i+1] - xs[i]
		for s := 0; s < steps; s++ {
			u := float64(s) / float64(steps)
			h00 := 2*u*u*u - 3*u*u + 1
			h10 := u*u*u - 2*u*u + u
			h01 := -2*u*u*u + 3*u*u
			h11 := u*u*u - u*u
			out = append(out, [2]float64{xs[i] + u*h,
				h00*ys[i] + h10*h*t[i] + h01*ys[i+1] + h11*h*t[i+1]})
		}
	}
	return append(out, [2]float64{xs[n-1], ys[n-1]})
}

// stroke рисует ломаную толщиной width со сглаженными краями.
func (c *sparkCanvas) stroke(pts [][2]float64, width float64, col [3]float64, alpha float64) {
	hw := width / 2
	cov := make([]float64, c.w*c.h)
	for i := 0; i+1 < len(pts); i++ {
		ax, ay, bx, by := pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1]
		x0 := int(math.Floor(math.Min(ax, bx) - hw - 1))
		x1 := int(math.Ceil(math.Max(ax, bx) + hw + 1))
		y0 := int(math.Floor(math.Min(ay, by) - hw - 1))
		y1 := int(math.Ceil(math.Max(ay, by) + hw + 1))
		dx, dy := bx-ax, by-ay
		ll := dx*dx + dy*dy
		for y := max(y0, 0); y <= min(y1, c.h-1); y++ {
			for x := max(x0, 0); x <= min(x1, c.w-1); x++ {
				px, py := float64(x)+.5, float64(y)+.5
				u := 0.0
				if ll > 0 {
					u = math.Max(0, math.Min(1, ((px-ax)*dx+(py-ay)*dy)/ll))
				}
				d := math.Hypot(px-(ax+u*dx), py-(ay+u*dy))
				if a := hw + .5 - d; a > cov[y*c.w+x] {
					cov[y*c.w+x] = math.Min(1, a)
				}
			}
		}
	}
	for i, a := range cov {
		c.blend(i%c.w, i/c.w, col, a*alpha)
	}
}

// fillUnder заливает область под кривой вертикальным градиентом
// (topA у верхней границы графика → 0 у основания).
func (c *sparkCanvas) fillUnder(pts [][2]float64, top, base, topA float64, col [3]float64) {
	if len(pts) < 2 {
		return
	}
	j := 0
	for x := int(pts[0][0]); x <= int(math.Ceil(pts[len(pts)-1][0])) && x < c.w; x++ {
		cx := float64(x) + .5
		if cx < pts[0][0] || cx > pts[len(pts)-1][0] {
			continue
		}
		for j+1 < len(pts)-1 && pts[j+1][0] < cx {
			j++
		}
		a, b := pts[j], pts[j+1]
		yc := a[1]
		if b[0] > a[0] {
			yc = a[1] + (b[1]-a[1])*(cx-a[0])/(b[0]-a[0])
		}
		for y := int(yc); y < int(base) && y < c.h; y++ {
			cov := math.Max(0, math.Min(1, float64(y)+1-yc))
			g := 1 - (float64(y)+.5-top)/(base-top)
			c.blend(x, y, col, cov*topA*math.Max(0, g))
		}
	}
}

// disc — сглаженный круг.
func (c *sparkCanvas) disc(cx, cy, r float64, col [3]float64, alpha float64) {
	for y := int(cy - r - 1); y <= int(cy+r+1); y++ {
		for x := int(cx - r - 1); x <= int(cx+r+1); x++ {
			d := math.Hypot(float64(x)+.5-cx, float64(y)+.5-cy)
			c.blend(x, y, col, math.Max(0, math.Min(1, r+.5-d))*alpha)
		}
	}
}

// sparkPNG рисует мини-график w×h пикселей (scale — множитель толщин:
// картинка рисуется вдвое крупнее показа, чтобы не мылилась на 200%).
// Меньше двух точек — nil.
func sparkPNG(pts []tpGraphPt, w, h int, scale float64) []byte {
	n := len(pts)
	if n < 2 || w < 10 || h < 10 {
		return nil
	}
	top, base := 8*scale, float64(h)-2*scale
	left, right := 6*scale, float64(w)-10*scale
	maxV := 1.0
	for _, p := range pts {
		maxV = math.Max(maxV, math.Max(p.Down, p.Up))
	}
	maxV *= 1.08
	xs := make([]float64, n)
	yd := make([]float64, n)
	yu := make([]float64, n)
	for i, p := range pts {
		xs[i] = left + float64(i)*(right-left)/float64(n-1)
		yd[i] = top + (1-math.Max(0, p.Down)/maxV)*(base-top)
		yu[i] = top + (1-math.Max(0, p.Up)/maxV)*(base-top)
	}
	cd, cu := monoCurve(xs, yd, 16), monoCurve(xs, yu, 16)
	c := newSparkCanvas(w, h)
	c.fillUnder(cd, top, base, .30, sparkDown)
	c.stroke(cu, 2*scale, sparkUp, .85)
	c.stroke(cd, 2.5*scale, sparkDown, 1)
	lx, ly := xs[n-1], yd[n-1]
	c.disc(lx, ly, 8*scale, sparkDown, .22)
	c.disc(lx, ly, 4*scale, sparkDown, 1)
	return c.png()
}

// sparkFile пишет мини-график во временный каталог и возвращает путь.
// Имя каждый раз новое: Windows кеширует картинки тостов по пути.
// Старые файлы, кроме десяти последних (их ещё показывает центр
// уведомлений), удаляются.
func sparkFile(pts []tpGraphPt) string {
	data := sparkPNG(pts, 728, 136, 2)
	if data == nil {
		return ""
	}
	dir := filepath.Join(os.TempDir(), "SpeedTestTray")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	p := filepath.Join(dir, "spark-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".png")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return ""
	}
	if old, _ := filepath.Glob(filepath.Join(dir, "spark-*.png")); len(old) > 10 {
		sort.Slice(old, func(i, j int) bool {
			a, _ := os.Stat(old[i])
			b, _ := os.Stat(old[j])
			return a != nil && b != nil && a.ModTime().Before(b.ModTime())
		})
		for _, f := range old[:len(old)-10] {
			if f != p {
				os.Remove(f)
			}
		}
	}
	return p
}
