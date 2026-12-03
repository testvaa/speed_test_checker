//go:build !windows

package main

// Вне Windows wlanapi нет — список сетей не обновляем принудительно;
// netsh тоже отсутствует, так что скан вернёт «Wi-Fi недоступен».
// Чистые функции (парсеры, оценка каналов) живут в wifiscan.go и
// работают на всех платформах — их и тестирует CI.

func wifiTriggerScan() {}

// wifiOpenLocationSettings — вне Windows некуда открывать настройки.
func wifiOpenLocationSettings() {}

// netshDecode — вне Windows netsh не запускается, декодировать нечего.
func netshDecode(b []byte) string { return string(b) }
