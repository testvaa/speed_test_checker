//go:build windows

package main

// instance_windows.go — один экземпляр приложения на сеанс пользователя.
// Два процесса считали бы трафик дважды, писали бы одни и те же
// traffic.json/history.json и показывали две иконки в трее.
//
// Именованный мьютекс используется как флаг «процесс жив»: владение не
// берём (оно привязано к потоку ОС, а горутины по потокам переезжают) —
// объект существует, пока открыт хоть один дескриптор, и исчезает вместе
// с процессом-владельцем, даже если тот упал.

import (
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

var (
	instMu     sync.Mutex
	instHandle windows.Handle
)

// singleInstanceAcquire — true, если этот процесс единственный. Пока
// другой экземпляр жив, ждёт до wait (после обновления старый процесс
// ещё завершается); не дождался — false.
func singleInstanceAcquire(wait time.Duration) bool {
	name, err := windows.UTF16PtrFromString(`Local\SpeedTestTray.Instance`)
	if err != nil {
		return true
	}
	deadline := time.Now().Add(wait)
	for {
		h, err := windows.CreateMutex(nil, false, name)
		if err == nil {
			instMu.Lock()
			instHandle = h
			instMu.Unlock()
			return true
		}
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if err != windows.ERROR_ALREADY_EXISTS {
			appLogf("instance: CreateMutex: %v — запуск без проверки", err)
			return true // проверить не можем — не мешаем запуску
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// singleInstanceRelease — закрыть флаг при выходе (до запуска нового
// экземпляра рестартером).
func singleInstanceRelease() {
	instMu.Lock()
	defer instMu.Unlock()
	if instHandle != 0 {
		_ = windows.CloseHandle(instHandle)
		instHandle = 0
	}
}
