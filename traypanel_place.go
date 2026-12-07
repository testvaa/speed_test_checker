package main

// traypanel_place.go — где показать панель: чистая геометрия без Win32,
// чтобы покрыть тестами все положения панели задач (снизу/сверху/слева/
// справа, автоскрытие, панель задач на другом мониторе).

// tpRect — прямоугольник в физических пикселях (как RECT).
type tpRect struct{ Left, Top, Right, Bottom int32 }

func (r tpRect) W() int32 { return r.Right - r.Left }
func (r tpRect) H() int32 { return r.Bottom - r.Top }

// Сторона панели задач (как ABE_* у SHAppBarMessage).
const (
	edgeLeft   = 0
	edgeTop    = 1
	edgeRight  = 2
	edgeBottom = 3
)

// tpAnchorArea — область, к углу которой прижимается панель, и сторона
// панели задач. mon/work — rcMonitor/rcWork монитора под курсором; tb —
// прямоугольник панели задач (tbOK=false — неизвестен) и её сторона.
//
// Панель задач видна постоянно → work меньше mon с её стороны. При
// автоскрытии work == mon: тогда вычитаем прямоугольник панели задач,
// если она на этом мониторе, иначе — правый нижний угол монитора.
func tpAnchorArea(mon, work, tb tpRect, tbEdge int, tbOK bool) (tpRect, int) {
	switch {
	case work.Bottom < mon.Bottom:
		return work, edgeBottom
	case work.Top > mon.Top:
		return work, edgeTop
	case work.Left > mon.Left:
		return work, edgeLeft
	case work.Right < mon.Right:
		return work, edgeRight
	}
	area := mon
	if !tbOK || tb.Right <= mon.Left || tb.Left >= mon.Right ||
		tb.Bottom <= mon.Top || tb.Top >= mon.Bottom {
		return area, edgeBottom // панель задач на другом мониторе
	}
	switch tbEdge {
	case edgeTop:
		area.Top = max(area.Top, tb.Bottom)
	case edgeLeft:
		area.Left = max(area.Left, tb.Right)
	case edgeRight:
		area.Right = min(area.Right, tb.Left)
	default:
		tbEdge = edgeBottom
		area.Bottom = min(area.Bottom, tb.Top)
	}
	return area, tbEdge
}

// tpPlaceRect — позиция и размер панели w×h (физ. пиксели) в области
// area у стороны edge с отступом m: угол ближе к области уведомлений.
// Высота урезается до области (маленький экран при 150 %), позиция
// зажимается со всех четырёх сторон.
func tpPlaceRect(area tpRect, edge int, w, h, m int32) (x, y, ww, hh int32) {
	if maxW := area.W() - 2*m; w > maxW && maxW > 0 {
		w = maxW
	}
	if maxH := area.H() - 2*m; h > maxH && maxH > 0 {
		h = maxH
	}
	switch edge {
	case edgeTop:
		x, y = area.Right-w-m, area.Top+m
	case edgeLeft:
		x, y = area.Left+m, area.Bottom-h-m
	default: // снизу и справа — правый нижний угол
		x, y = area.Right-w-m, area.Bottom-h-m
	}
	x = max(area.Left+m, min(x, area.Right-w-m))
	y = max(area.Top+m, min(y, area.Bottom-h-m))
	return x, y, w, h
}
