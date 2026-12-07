//go:build !windows

package main

import "time"

// Заглушки панели трея для не-Windows: панель-флайаут — окно WebView2,
// существует только на Windows. Данные и действия (traypanel_types.go) и
// веб-слой (trayweb.go) кроссплатформенные; здесь только хост.

func trayPanelSetDashURL(string)       {}
func trayPanelStartInit()              {}
func trayPanelRepaint()                {}
func trayPanelToggle()                 {}
func trayPanelHide()                   {}
func trayPanelClose(time.Duration)     {}
func trayPanelSetPower(func(), func()) {}
