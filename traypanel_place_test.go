package main

import "testing"

// Монитор 1920×1080 (физ. пиксели), панель 340×530 DIP при 150 % → 510×795.
func TestTrayPanelPlacement(t *testing.T) {
	mon := tpRect{0, 0, 1920, 1080}
	const w, h, m = 510, 795, 18
	cases := []struct {
		name     string
		work, tb tpRect
		tbEdge   int
		tbOK     bool
		wantX    int32
		wantY    int32
		wantH    int32
	}{
		{"снизу", tpRect{0, 0, 1920, 1032}, tpRect{}, 0, false, 1920 - w - m, 1032 - h - m, h},
		{"сверху", tpRect{0, 48, 1920, 1080}, tpRect{}, 0, false, 1920 - w - m, 48 + m, h},
		{"слева", tpRect{62, 0, 1920, 1080}, tpRect{}, 0, false, 62 + m, 1080 - h - m, h},
		{"справа", tpRect{0, 0, 1858, 1080}, tpRect{}, 0, false, 1858 - w - m, 1080 - h - m, h},
		{"автоскрытие снизу", mon, tpRect{0, 1032, 1920, 1080}, edgeBottom, true, 1920 - w - m, 1032 - h - m, h},
		{"автоскрытие слева", mon, tpRect{0, 0, 62, 1080}, edgeLeft, true, 62 + m, 1080 - h - m, h},
		{"панель задач на другом мониторе", mon, tpRect{-1920, 1032, 0, 1080}, edgeBottom, true, 1920 - w - m, 1080 - h - m, h},
	}
	for _, c := range cases {
		area, edge := tpAnchorArea(mon, c.work, c.tb, c.tbEdge, c.tbOK)
		x, y, _, hh := tpPlaceRect(area, edge, w, h, m)
		if x != c.wantX || y != c.wantY || hh != c.wantH {
			t.Errorf("%s: (%d,%d) h=%d, хочу (%d,%d) h=%d", c.name, x, y, hh, c.wantX, c.wantY, c.wantH)
		}
		// всегда внутри области
		if x < area.Left || y < area.Top || x+w > area.Right || y+hh > area.Bottom {
			t.Errorf("%s: панель вне области %+v", c.name, area)
		}
	}
}

// Ноутбук 1366×768 при 150 %: рабочая область ниже панели — высота
// урезается, страница прокручивается.
func TestTrayPanelPlacementSmallScreen(t *testing.T) {
	mon := tpRect{0, 0, 1366, 768}
	work := tpRect{0, 0, 1366, 696}
	area, edge := tpAnchorArea(mon, work, tpRect{}, 0, false)
	x, y, w, h := tpPlaceRect(area, edge, 510, 795, 18)
	if h != 696-36 || y != 18 || x != 1366-510-18 || w != 510 {
		t.Errorf("(%d,%d) %d×%d, хочу (838,18) 510×660", x, y, w, h)
	}
}

// Второй монитор слева с отрицательными координатами.
func TestTrayPanelPlacementNegativeMonitor(t *testing.T) {
	mon := tpRect{-2560, 0, 0, 1440}
	work := tpRect{-2560, 0, 0, 1392}
	area, edge := tpAnchorArea(mon, work, tpRect{}, 0, false)
	x, y, _, _ := tpPlaceRect(area, edge, 340, 530, 12)
	if x != -340-12 || y != 1392-530-12 {
		t.Errorf("(%d,%d), хочу (-352,850)", x, y)
	}
}
