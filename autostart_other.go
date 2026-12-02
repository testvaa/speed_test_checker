//go:build !windows

package main

// Вне Windows автозапуск не реализован (пункт меню трея и тумблер
// дашборда скрыты по флагу autostartOk в /api/state).

func autostartSet(on bool) error {
	_ = on
	return nil // no-op
}
