package main

import (
	"bytes"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestToastXML(t *testing.T) {
	xml := toastXML("Хорошая скорость",
		[2]string{"↓ 72.0 · ↑ 82.9 Мбит/с", "пинг 98 мс · потери 0.0%"},
		`C:\Temp\SpeedTestTray\notify-ok.png`)
	for _, want := range []string{
		`hint-crop="circle" src="C:\Temp\SpeedTestTray\notify-ok.png"`,
		`<text>Хорошая скорость</text>`,
		`<text>↓ 72.0 · ↑ 82.9 Мбит/с</text>`,
		`<text>пинг 98 мс · потери 0.0%</text>`,
		`ms-winsoundevent:Notification.Default`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("toastXML без %q\nXML: %s", want, xml)
		}
	}
}

func TestToastXMLEmpty(t *testing.T) {
	xml := toastXML("Только заголовок", [2]string{"", ""}, "")
	if strings.Contains(xml, "<image") {
		t.Errorf("без иконки не должно быть <image>: %s", xml)
	}
	if n := strings.Count(xml, "<text>"); n != 1 {
		t.Errorf("<text> = %d, хочу 1 (только заголовок): %s", n, xml)
	}
}

func TestToastXMLEscape(t *testing.T) {
	xml := toastXML(`Авария "X" & <тест>`, [2]string{`'кавычка' и <b>`, ""}, "")
	for _, want := range []string{
		"Авария &quot;X&quot; &amp; &lt;тест&gt;",
		"&apos;кавычка&apos; и &lt;b&gt;",
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("toastXML без %q\nXML: %s", want, xml)
		}
	}
	if strings.Contains(xml, `"X"`) || strings.Contains(xml, " & ") {
		t.Errorf("сырой HTML не экранирован: %s", xml)
	}
}

func TestSplitToastLines(t *testing.T) {
	if got := splitToastLines("строка1\nстрока2\nхвост"); got != [2]string{"строка1", "строка2"} {
		t.Errorf("splitToastLines(3 строки) = %v", got)
	}
	if got := splitToastLines("одна"); got != [2]string{"одна", ""} {
		t.Errorf("splitToastLines(одна) = %v", got)
	}
	if got := splitToastLines("a\r\nb"); got != [2]string{"a", "b"} {
		t.Errorf("splitToastLines(CRLF) = %v", got)
	}
}

func TestToastSpecXML(t *testing.T) {
	xml := toastSpec{
		Title: "Высокий пинг", Icon: `C:\t\notify-warn.png`,
		Cols:   []toastCol{{"73.8", "↓ Мбит/с"}, {"119", "пинг, мс"}},
		Image:  `C:\t\spark-1.png`,
		Attrib: "Interhive OU · Vilnius · 14:32",
		Launch: "http://127.0.0.1:8787", Button: "Открыть дашборд",
		Silent: true,
	}.XML()
	for _, want := range []string{
		`launch="http://127.0.0.1:8787"`,
		`<group><subgroup hint-weight="1"><text hint-style="base">73.8</text><text hint-style="captionSubtle">↓ Мбит/с</text></subgroup>`,
		`<image src="C:\t\spark-1.png"/>`,
		`<text placement="attribution">Interhive OU · Vilnius · 14:32</text>`,
		`<action content="Открыть дашборд" activationType="protocol" arguments="http://127.0.0.1:8787"/>`,
		`<audio silent="true"/>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("XML без %q\n%s", want, xml)
		}
	}
	// без адреса — ни launch, ни кнопки
	if x := (toastSpec{Title: "x", Button: "b"}).XML(); strings.Contains(x, "<actions>") || strings.Contains(x, "launch=") {
		t.Errorf("кнопка без адреса: %s", x)
	}
}

// Каждый статус общего расчёта имеет заголовок тоста на обоих языках.
func TestToastTitleKeys(t *testing.T) {
	for _, c := range [][3]float64{{100, 10, 0}, {30, 10, 0}, {5, 10, 0}, {100, 150, 0}, {100, 10, 2}} {
		_, key := qualityLevel(c[0], c[1], c[2], 10, 50)
		tk, ok := toastTitleKey[key]
		if !ok {
			t.Fatalf("нет заголовка тоста для %q", key)
		}
		if e, ok := i18nTable[tk]; !ok || e[0] == "" || e[1] == "" {
			t.Errorf("нет строки %q на RU/EN", tk)
		}
	}
}

func TestSparkPNG(t *testing.T) {
	if sparkPNG([]tpGraphPt{{Down: 1}}, 100, 40, 1) != nil {
		t.Error("одна точка — графика быть не должно")
	}
	pts := []tpGraphPt{{Down: 50, Up: 40}, {Down: 70, Up: 45}, {Down: 60, Up: 52}, {Down: 74, Up: 86}}
	data := sparkPNG(pts, 364, 68, 1)
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 364 || b.Dy() != 68 {
		t.Fatalf("размер %v", b)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Errorf("угол не прозрачный: a=%d", a)
	}
	// последняя точка скачивания — непрозрачная зелёная
	maxV := 86 * 1.08
	lx := int(364 - 10 - 1)
	ly := int(8 + (1-74/maxV)*(68-2-8))
	c := color.NRGBAModel.Convert(img.At(lx, ly)).(color.NRGBA)
	if c.A < 200 || c.G < c.R || c.G < c.B {
		t.Errorf("в последней точке не зелёный: %+v", c)
	}
}
