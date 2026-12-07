package main

// Разметка тоста (платформонезависимая чистая функция, тестируется):
// adaptive-тост ToastGeneric — круглая иконка (appLogoOverride +
// hint-crop="circle"), заголовок жирной строкой и до двух строк текста.
// Выглядит как аккуратное системное уведомление: без эмодзи, единицы
// измерения один раз, разделитель — средняя точка.

import (
	"strings"
)

// toastCol — колонка показателя: крупное значение и подпись под ним.
type toastCol struct{ Value, Caption string }

// toastSpec — содержимое тоста. Пустые поля в разметку не попадают.
type toastSpec struct {
	Title    string
	Lines    [2]string  // обычные строки под заголовком
	IconName string     // ok / warn / bad — для иконки и других ОС
	Icon     string     // путь к круглой иконке (appLogoOverride)
	Cols     []toastCol // строка показателей (adaptive group, до 4 колонок)
	Image    string     // путь к картинке во всю ширину (мини-график)
	Attrib   string     // мелкая подпись внизу: сеть · сервер · время
	Launch   string     // адрес, который откроет клик по тосту
	Button   string     // подпись кнопки; ведёт на Launch
	Silent   bool       // без звука (штатный результат)
}

// toastXML собирает XML простого тоста: заголовок и до двух строк.
func toastXML(title string, lines [2]string, iconPath string) string {
	return toastSpec{Title: title, Lines: lines, Icon: iconPath}.XML()
}

// XML — adaptive-тост ToastGeneric. Порядок: иконка, заголовок, строки,
// колонки показателей, мини-график, подпись-атрибуция, кнопка.
func (t toastSpec) XML() string {
	var b strings.Builder
	b.WriteString(`<toast activationType="protocol" duration="short"`)
	if t.Launch != "" {
		b.WriteString(` launch="` + xmlEscape(t.Launch) + `"`)
	}
	b.WriteString(`><visual><binding template="ToastGeneric">`)
	if t.Icon != "" {
		b.WriteString(`<image placement="appLogoOverride" hint-crop="circle" src="` + xmlEscape(t.Icon) + `"/>`)
	}
	if t.Title != "" {
		b.WriteString(`<text>` + xmlEscape(t.Title) + `</text>`)
	}
	for _, l := range t.Lines {
		if l != "" {
			b.WriteString(`<text>` + xmlEscape(l) + `</text>`)
		}
	}
	if len(t.Cols) > 0 {
		b.WriteString(`<group>`)
		for _, c := range t.Cols {
			// hint-weight: равные доли ширины — без него Windows 11 даёт
			// колонкам ширину ~160 px и четвёртая уходит за край тоста
			b.WriteString(`<subgroup hint-weight="1"><text hint-style="base">` + xmlEscape(c.Value) +
				`</text><text hint-style="captionSubtle">` + xmlEscape(c.Caption) + `</text></subgroup>`)
		}
		b.WriteString(`</group>`)
	}
	if t.Image != "" {
		b.WriteString(`<image src="` + xmlEscape(t.Image) + `"/>`)
	}
	if t.Attrib != "" {
		b.WriteString(`<text placement="attribution">` + xmlEscape(t.Attrib) + `</text>`)
	}
	b.WriteString(`</binding></visual>`)
	if t.Button != "" && t.Launch != "" {
		b.WriteString(`<actions><action content="` + xmlEscape(t.Button) +
			`" activationType="protocol" arguments="` + xmlEscape(t.Launch) + `"/></actions>`)
	}
	if t.Silent {
		b.WriteString(`<audio silent="true"/>`)
	} else {
		b.WriteString(`<audio src="ms-winsoundevent:Notification.Default"/>`)
	}
	b.WriteString(`</toast>`)
	return b.String()
}

// plainText — тот же тост одной строкой текста (для macOS и Linux).
func (t toastSpec) plainText() string {
	var parts []string
	for _, l := range t.Lines {
		if l != "" {
			parts = append(parts, l)
		}
	}
	if len(t.Cols) > 0 {
		var cs []string
		for _, c := range t.Cols {
			cs = append(cs, c.Value+" "+c.Caption)
		}
		parts = append(parts, strings.Join(cs, " · "))
	}
	if t.Attrib != "" {
		parts = append(parts, t.Attrib)
	}
	return strings.Join(parts, "\n")
}

// splitToastLines режет сообщение на две строки тоста по \n (лишнее — в
// последнюю строку, Windows сам перенесёт длинный текст).
func splitToastLines(msg string) [2]string {
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	parts := strings.SplitN(msg, "\n", 3)
	var out [2]string
	if len(parts) > 0 {
		out[0] = parts[0]
	}
	if len(parts) > 1 {
		out[1] = parts[1]
	}
	return out
}

// xmlEscape — экранирование для текста и атрибутов XML.
func xmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}
