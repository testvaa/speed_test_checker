//go:build windows

package main

// Автозапуск при старте Windows: пункт в HKCU\...\Run — обычный
// пользовательский раздел реестра, права администратора не нужны.
// Значение — путь к exe в кавычках (пути с пробелами работают).
// Источник правды — config.json; при старте приложения реестр
// сверяется с ним (см. reconcileAutostart).

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	autostartRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartValue  = "SpeedTestTray"
)

// autostartSet включает/выключает автозапуск (пункт реестра Run).
func autostartSet(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartRunKey,
		registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	if !on {
		// нет значения — уже выключено, это не ошибка
		if err := k.DeleteValue(autostartValue); err != nil &&
			!errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(autostartValue, `"`+exe+`"`)
}
