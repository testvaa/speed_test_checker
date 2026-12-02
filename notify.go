package main

// Разметка тоста (платформонезависимая чистая функция, тестируется):
// adaptive-тост ToastGeneric — круглая иконка (appLogoOverride +
// hint-crop="circle"), заголовок жирной строкой и до двух строк текста.
// Выглядит как аккуратное системное уведомление: без эмодзи, единицы
// измерения один раз, разделитель — средняя точка.

import (
	"strings"
)

// toastXML собирает XML тоста. iconPath пуст — иконка не показывается;
// пустые строки текста пропускаются (Windows сам решает, что жирным).
func toastXML(title string, lines [2]string, iconPath string) string {
	var b strings.Builder
	b.WriteString(`<toast activationType="protocol" duration="short"><visual><binding template="ToastGeneric">`)
	if iconPath != "" {
		b.WriteString(`<image placement="appLogoOverride" hint-crop="circle" src="` + xmlEscape(iconPath) + `"/>`)
	}
	if title != "" {
		b.WriteString(`<text>` + xmlEscape(title) + `</text>`)
	}
	for _, l := range lines {
		if l != "" {
			b.WriteString(`<text>` + xmlEscape(l) + `</text>`)
		}
	}
	b.WriteString(`</binding></visual>`)
	b.WriteString(`<audio src="ms-winsoundevent:Notification.Default"/>`)
	b.WriteString(`</toast>`)
	return b.String()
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
