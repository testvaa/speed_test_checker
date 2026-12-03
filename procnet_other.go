//go:build !windows

package main

import "errors"

// Заглушки для не-Windows: карточка продолжает работать через gopsutil,
// но без имён служб svchost, кэша DNS и страницы «Использование данных».

func servicesByPid() map[uint32][]string { return nil }

func dnsCacheIPNames() map[string]string { return nil }

func openDataUsage() error { return errors.New("ms-settings: windows only") }
