//go:build windows

package main

// Тосты Windows: тот же механизм, что у go-toast (временный .ps1 с BOM,
// скрытый PowerShell, WinRT ToastNotificationManager), но XML собирается
// в Go и передаётся в скрипт в base64 — без проблем с кавычками и юникодом.
// Иконка — круглая (hint-crop), 256×256, не мылится на масштабировании DPI.

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// toastAppID — имя приложения в уведомлениях (видно в шапке тоста).
const toastAppID = "Speed Test Tray"

// pushToast показывает тост: заголовок и до двух строк текста (message
// режется по \n), круглая цветная иконка ok/warn/bad.
func pushToast(title, message, icon string) {
	xml := toastXML(title, splitToastLines(message), toastIconPath(icon))
	showToastXML(xml)
}

// pushToastSpec показывает тост с колонками, мини-графиком и кнопкой.
func pushToastSpec(t toastSpec) {
	if t.Icon == "" && t.IconName != "" {
		t.Icon = toastIconPath(t.IconName)
	}
	showToastXML(t.XML())
}

// showToastXML запускает PowerShell с собранным XML (base64 внутри скрипта,
// поэтому содержимое тоста не может сломать сам скрипт).
func showToastXML(xml string) {
	const head = `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$xmlDoc = New-Object Windows.Data.Xml.Dom.XmlDocument
$xmlDoc.LoadXml([System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('`
	const tail = `')))
$toast = New-Object Windows.UI.Notifications.ToastNotification $xmlDoc
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('` + toastAppID + `').Show($toast)
`
	script := head + base64.StdEncoding.EncodeToString([]byte(xml)) + tail

	file := filepath.Join(os.TempDir(), "SpeedTestTray-toast.ps1")
	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte(script)...)
	if err := os.WriteFile(file, bom, 0o600); err != nil {
		return
	}
	defer os.Remove(file)
	cmd := exec.Command("PowerShell", "-ExecutionPolicy", "Bypass", "-NoProfile", "-File", file)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}
