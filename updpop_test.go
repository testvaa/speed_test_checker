package main

import "testing"

// TestUpdPopWant — когда плашка показывается, а когда нет.
func TestUpdPopWant(t *testing.T) {
	mk := func(st string) updateState { return updateState{State: st} }
	cases := []struct {
		prev, st  string
		vis       bool
		autoHideN bool // есть ли авто-скрытие
	}{
		{updIdle, updChecking, false, false},   // проверка не всплывает
		{updIdle, updDownloading, true, false}, // закачка — показать, ждать
		{updChecking, updDownloading, true, false},
		{updDownloading, updReady, true, false}, // готово — ждём пользователя
		{updReady, updApplying, true, false},    // установка — краткая плашка
		{updIdle, updError, false, false},       // ошибка проверки — не всплывать
		{updDownloading, updError, true, true},  // провал закачки — показать и погасить
		{updDownloading, updIdle, false, false}, // отмена — скрыть
		{updDownloading, updDownloading, true, false},
	}
	for i, c := range cases {
		vis, ah := updPopWant(c.prev, mk(c.st))
		if vis != c.vis {
			t.Errorf("случай %d (%s→%s): vis=%v, хочу %v", i, c.prev, c.st, vis, c.vis)
		}
		if (ah > 0) != c.autoHideN {
			t.Errorf("случай %d (%s→%s): autoHide=%v, хочу %v", i, c.prev, c.st, ah, c.autoHideN)
		}
	}
}

// TestUpdPopLabels — подписи плашки в обоих языках без «%!(…».
func TestUpdPopLabels(t *testing.T) {
	oldCancel, oldApply := updPopOnCancel, updPopOnApply
	defer func() { updPopOnCancel, updPopOnApply = oldCancel, oldApply }()
	updPopOnCancel, updPopOnApply = nil, nil

	dl := updateState{State: updDownloading, Latest: "v1.9.0",
		Recv: 12_580_000, Total: 47_200_000}

	SetLang(LangRu)
	updPopMu.Lock()
	updPopCur = dl
	updPopMu.Unlock()
	if title := updPopTitle(); title != "Обновление v1.9.0" {
		t.Errorf("ru title = %q", title)
	}
	sub := updPopSub()
	want := "27% · 12.0 из 45.0 МБ · клик — отмена"
	if sub != want {
		t.Errorf("ru sub = %q, хочу %q", sub, want)
	}

	updPopMu.Lock()
	updPopCur = updateState{State: updReady, Latest: "v1.9.0"}
	updPopMu.Unlock()
	if title := updPopTitle(); title != "Обновление v1.9.0 готово" {
		t.Errorf("ru ready title = %q", title)
	}

	SetLang(LangEn)
	updPopMu.Lock()
	updPopCur = dl
	updPopMu.Unlock()
	if title := updPopTitle(); title != "Updating to v1.9.0" {
		t.Errorf("en title = %q", title)
	}
	if sub := updPopSub(); sub != "27% · 12.0 of 45.0 MB · click to cancel" {
		t.Errorf("en sub = %q", sub)
	}
	SetLang(LangRu) // вернуть состояние тестов
}
