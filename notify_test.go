package main

import (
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
