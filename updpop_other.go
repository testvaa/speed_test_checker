//go:build !windows

package main

// Плашки обновления у трея на других платформах нет: оконная часть — no-op.

func updPopWinShow() {}

func updPopWinHide() {}

func updPopWinRepaint() {}
