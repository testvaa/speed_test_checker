package main

// Плашка обновления у трея (пожелание пользователя: «Обновление 50%» над
// треем): тёмная карточка с живым прогрессом скачивания. Клик — отмена
// закачки, установка готового обновления или скрытие ошибки.
// Оконная часть — updpop_windows.go (на других платформах заглушки),
// здесь — платформонезависимый клей: когда показывать, что писать, что
// делает клик.

import (
	"fmt"
	"sync"
	"time"
)

// Действия по клику (замыкания ставит main.go — апдейтер один на процесс).
var (
	updPopOnCancel func() // отменить закачку
	updPopOnApply  func() // установить готовое обновление и перезапуститься
)

// updPopCur — последнее состояние апдейтера (для отрисовки и подписи).
var (
	updPopMu   sync.Mutex
	updPopCur  updateState
	updPopVis  bool
	updPopHide *time.Timer // авто-скрытие ошибок
)

// updPopPush — реакция на смену состояния апдейтера (в OnChanged).
func updPopPush(s updateState) {
	updPopMu.Lock()
	prev := updPopCur.State
	updPopCur = s
	vis, autoHide := updPopWant(prev, s)
	if updPopHide != nil {
		updPopHide.Stop()
		updPopHide = nil
	}
	if vis && autoHide > 0 {
		updPopHide = time.AfterFunc(autoHide, updPopHideNow)
	}
	was := updPopVis
	updPopVis = vis
	updPopMu.Unlock()

	switch {
	case vis && !was:
		updPopWinShow()
	case vis && was:
		updPopWinRepaint() // прогресс обновился — перерисовать
	case !vis && was:
		updPopWinHide()
	}
}

// updPopWant — показывать ли плашку для перехода prev→s и на сколько.
func updPopWant(prev string, s updateState) (vis bool, autoHide time.Duration) {
	switch s.State {
	case updDownloading, updReady, updApplying:
		return true, 0 // закачка и «готово» висят, пока пользователь не решит
	case updError:
		if prev == updDownloading {
			return true, 8 * time.Second // провал закачки: показать и погасить
		}
		return false, 0 // ошибки проверки — молча (тосты и так есть)
	}
	return false, 0 // проверка/idle — плашку не трогаем
}

// updPopHideNow — убрать плашку с экрана.
func updPopHideNow() {
	updPopMu.Lock()
	if !updPopVis {
		updPopMu.Unlock()
		return
	}
	updPopVis = false
	if updPopHide != nil {
		updPopHide.Stop()
		updPopHide = nil
	}
	updPopMu.Unlock()
	updPopWinHide()
}

// updPopClick — клик по плашке (вызывается из оконной части).
func updPopClick() {
	updPopMu.Lock()
	st := updPopCur.State
	updPopMu.Unlock()

	switch st {
	case updDownloading:
		updPopHideNow()
		if updPopOnCancel != nil {
			updPopOnCancel() // отмена закачки (апдейтер вернёт idle)
		}
	case updReady:
		if updPopOnApply != nil {
			updPopOnApply() // установка: подмена exe и перезапуск
		}
	default: // ошибка/прочее — просто скрыть
		updPopHideNow()
	}
}

// updPopTitle — первая строка (крупная): что происходит.
func updPopTitle() string {
	updPopMu.Lock()
	defer updPopMu.Unlock()
	switch updPopCur.State {
	case updDownloading:
		return fmt.Sprintf(T("tray_updp_downloading"), updPopCur.Latest)
	case updReady:
		return fmt.Sprintf(T("tray_updp_ready"), updPopCur.Latest)
	case updApplying:
		return T("tray_updp_applying")
	case updError:
		return T("tray_updp_error")
	}
	return T("tray_updp_title")
}

// updPopSub — вторая строка (мелкая): подсказка по клику + проценты.
func updPopSub() string {
	updPopMu.Lock()
	s := updPopCur
	updPopMu.Unlock()

	switch s.State {
	case updDownloading:
		pct := 0
		if s.Total > 0 {
			pct = int(float64(s.Recv)/float64(s.Total)*100 + 0.5)
		}
		return fmt.Sprintf(T("tray_updp_progress"), pct,
			float64(s.Recv)/(1<<20), float64(s.Total)/(1<<20))
	case updReady:
		return T("tray_updp_click_install")
	case updApplying:
		return T("tray_updp_click_wait")
	case updError:
		return T("tray_updp_click_hide")
	}
	return ""
}
