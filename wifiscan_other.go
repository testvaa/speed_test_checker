//go:build !windows

package main

import "errors"

// Вне Windows wlanapi нет — список сетей не обновляем принудительно;
// запасной путь через netsh тоже отсутствует, так что скан вернёт
// «Wi-Fi недоступен». Чистые функции (парсеры, оценка каналов) живут
// в wifiscan.go и работают на всех платформах — их и тестирует CI.

var errWifiNotSupported = errors.New("wifi scan: not supported on this platform")

func wifiTriggerScan() {}

// wifiAcquireNative — вне Windows данных нет.
func wifiAcquireNative() ([]wifiBss, *wifiCur, error) {
	return nil, nil, errWifiNotSupported
}

// wifiOpenLocationSettings — вне Windows некуда открывать настройки.
func wifiOpenLocationSettings() {}

// netshDecode — вне Windows netsh не запускается, декодировать нечего.
func netshDecode(b []byte) string { return string(b) }
