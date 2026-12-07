package main

// applog.go — общий журнал app_debug.log рядом с config.json. В релизной
// сборке (-H=windowsgui) stderr нет, поэтому всё, что важно для разбора
// сбоев (паники, HRESULT WebView2, битый конфиг), пишется сюда.
// При размере больше appLogMax файл переезжает в app_debug.log.1.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const appLogMax = 1 << 20 // 1 МБ

var (
	appLogMu   sync.Mutex
	appLogPath string // пусто — только stderr (тесты, до LoadConfig)
)

// appLogInit задаёт каталог журнала (каталог config.json).
func appLogInit(dir string) {
	appLogMu.Lock()
	appLogPath = filepath.Join(dir, "app_debug.log")
	appLogMu.Unlock()
}

// appLogf пишет строку с отметкой времени в журнал и в stderr.
func appLogf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	fmt.Fprintln(os.Stderr, msg)
	appLogMu.Lock()
	defer appLogMu.Unlock()
	if appLogPath == "" {
		return
	}
	if st, err := os.Stat(appLogPath); err == nil && st.Size() > appLogMax {
		_ = os.Rename(appLogPath, appLogPath+".1")
	}
	f, err := os.OpenFile(appLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
	_ = f.Close()
}
