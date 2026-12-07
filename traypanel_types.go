package main

// traypanel_types.go — общие типы и провайдер панели трея (без сборочных
// тегов: используются Win32-хостом WebView2, HTTP-слоем trayweb.go и
// заглушкой для linux/macOS).

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// trayPanelData — снимок данных панели для отрисовки.
type trayPanelData struct {
	Has      bool // есть удачный замер (Down/Up/... — из него)
	Checking bool
	Phase    string  // фаза идущей проверки: meta/ping/download/upload/loss
	Frac     float64 // доля фазы 0..1
	Err      string  // последняя проверка не удалась (текст ошибки)
	ErrTS    string  // «15:04» неудачной проверки
	Down, Up float64
	Ping     float64
	Jitter   float64
	Loss     float64
	IP       string
	Net      string
	Server   string // «Vilnius (VNO)»
	TS       string
	NowDown  float64
	NowUp    float64
	DayDown  int64
	DayUp    int64
	MonDown  int64
	MonUp    int64
	Interval int
	Bad      float64
	Good     float64
	// страница «Настройки»
	DL, UL    int
	Notif     string // all / problems / off
	Prov      string // сервис замера: cloudflare / mlab / librespeed
	Lang      string // ru / en
	AutoStart bool
	AutoUpd   bool
	// вид панели: список (вариант Б) или график (вариант В) — временный выбор
	Graph  bool
	Series []tpGraphPt // последние удачные замеры для линии графика
}

// tpGraphPt — точка линии графика (результат одного замера).
type tpGraphPt struct {
	Down, Up float64
	TS       time.Time // время замера — для подсказки графика
}

// trayPanelActions — колбэки панели (проводит trayui.go).
type trayPanelActions struct {
	onRun, onDash, onQuit  func()
	onInterval             func(int)
	onDL, onUL             func(int)
	onBad, onGood          func(float64)
	onNotif                func(string)
	onLang                 func(string)
	onAutoStart, onAutoUpd func(bool)
	onStyle                func(graph bool)
	onProv                 func(string)
}

var (
	tpProvMu     sync.Mutex
	tpProviderFn func() trayPanelData
	tpSeriesFn   func() []tpGraphPt
	tpAct        atomic.Pointer[trayPanelActions]
)

func trayPanelSetProvider(p func() trayPanelData) {
	tpProvMu.Lock()
	tpProviderFn = p
	tpProvMu.Unlock()
}

// trayPanelSetSeries — поставщик последних замеров для линии графика
// (вариант В; зовёт main.go при старте).
func trayPanelSetSeries(fn func() []tpGraphPt) {
	tpProvMu.Lock()
	tpSeriesFn = fn
	tpProvMu.Unlock()
}

func trayPanelSetActions(a trayPanelActions) { tpAct.Store(&a) }

// tpActions — текущие колбэки (пустой набор до build()).
func tpActions() trayPanelActions {
	if p := tpAct.Load(); p != nil {
		return *p
	}
	return trayPanelActions{}
}

// trayPanelState — снимок данных панели (провайдер + серия замеров).
// Безопасно из любого горутины; провайдер nil до build() — нулевые данные.
func trayPanelState() trayPanelData {
	tpProvMu.Lock()
	p, sf := tpProviderFn, tpSeriesFn
	tpProvMu.Unlock()
	var d trayPanelData
	if p != nil {
		d = p()
	}
	if sf != nil {
		d.Series = sf()
	}
	return d
}

// ── протокол страница → хост ───────────────────────────────────────────

// tpMsg — сообщение tray.html: {"act":"…"} плюс ровно одно значение:
// v — число (минуты, МБ, Мбит/с), s — строка (режим, язык), b — флаг.
type tpMsg struct {
	Act string  `json:"act"`
	V   float64 `json:"v"`
	S   string  `json:"s"`
	B   bool    `json:"b"`
}

// tpParseMsg разбирает сообщение страницы. Ошибка — повод записать в
// журнал: значит, страница и хост разошлись в протоколе.
func tpParseMsg(raw string) (tpMsg, error) {
	var m tpMsg
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return m, fmt.Errorf("tray msg %q: %w", truncate(raw, 120), err)
	}
	if m.Act == "" {
		return m, fmt.Errorf("tray msg %q: нет act", truncate(raw, 120))
	}
	return m, nil
}

// tpIntChoice — v целое и входит в список выбора.
func tpIntChoice(v float64, choices []int) (int, bool) {
	if v != math.Trunc(v) || v < 1 || v > 1e6 {
		return 0, false
	}
	n := int(v)
	return n, slices.Contains(choices, n)
}

// trayPanelDispatch — действие веб-панели по имени. Значения принимаются
// только из тех же списков выбора, что и в меню трея: страница — чужой
// код по отношению к конфигу, и опечатка в ней не должна превращаться в
// интервал 0 или 10⁹ минут. true — действие узнано и значение допустимо.
func trayPanelDispatch(m tpMsg) bool {
	act := tpActions()
	switch m.Act {
	case "run":
		if trayPanelState().Checking {
			return true // проверка уже идёт — повторный клик игнорируем
		}
		if act.onRun != nil {
			act.onRun()
		}
	case "dash":
		if act.onDash != nil {
			act.onDash()
		}
	case "interval":
		n, ok := tpIntChoice(m.V, intervalChoices)
		if !ok {
			return false
		}
		if act.onInterval != nil {
			act.onInterval(n)
		}
	case "dl":
		n, ok := tpIntChoice(m.V, downloadChoices)
		if !ok {
			return false
		}
		if act.onDL != nil {
			act.onDL(n)
		}
	case "ul":
		n, ok := tpIntChoice(m.V, uploadChoices)
		if !ok {
			return false
		}
		if act.onUL != nil {
			act.onUL(n)
		}
	case "bad":
		if !slices.Contains(badChoices, m.V) {
			return false
		}
		if act.onBad != nil {
			act.onBad(m.V)
		}
	case "good":
		if !slices.Contains(goodChoices, m.V) {
			return false
		}
		if act.onGood != nil {
			act.onGood(m.V)
		}
	case "notif":
		if m.S != "all" && m.S != "problems" && m.S != "off" {
			return false
		}
		if act.onNotif != nil {
			act.onNotif(m.S)
		}
	case "prov":
		if !validProvider(m.S) {
			return false
		}
		if act.onProv != nil {
			act.onProv(m.S)
		}
	case "lang":
		if m.S != LangRu && m.S != LangEn {
			return false
		}
		if act.onLang != nil {
			act.onLang(m.S)
		}
	case "autostart":
		if act.onAutoStart != nil {
			act.onAutoStart(m.B)
		}
	case "autoupd":
		if act.onAutoUpd != nil {
			act.onAutoUpd(m.B)
		}
	case "style":
		if act.onStyle != nil {
			act.onStyle(m.B)
		}
	default:
		return false
	}
	return true
}

// ── единый статус канала (иконка трея, бейдж панели) ────────────────────

// Пороги качества: пинг и потери. Скорость — по зонам из настроек
// (BadMbps/GoodMbps), как у иконки трея.
const (
	pingWarnMs  = 100.0
	pingBadMs   = 250.0
	lossWarnPct = 1.0
	lossBadPct  = 5.0
)

// Уровни статуса по возрастанию серьёзности.
const (
	lvlOK   = "ok"
	lvlWarn = "warn"
	lvlBad  = "bad"
)

func lvlRank(l string) int {
	switch l {
	case lvlBad:
		return 2
	case lvlWarn:
		return 1
	}
	return 0
}

// qualityLevel — уровень замера и ключ подписи-причины (trayp_st_*).
// Причина — худший из показателей; при равенстве важнее скорость, потом
// пинг, потом потери. Чистая функция: одна на иконку, бейдж и тесты.
func qualityLevel(down, ping, loss, bad, good float64) (level, key string) {
	level, key = lvlOK, "st_ok"
	try := func(l, k string) {
		if lvlRank(l) > lvlRank(level) {
			level, key = l, k
		}
	}
	switch {
	case down < bad:
		try(lvlBad, "st_bad")
	case down < good:
		try(lvlWarn, "st_slow")
	}
	switch {
	case ping >= pingBadMs:
		try(lvlBad, "st_ping")
	case ping >= pingWarnMs:
		try(lvlWarn, "st_ping")
	}
	switch {
	case loss >= lossBadPct:
		try(lvlBad, "st_loss")
	case loss >= lossWarnPct:
		try(lvlWarn, "st_loss")
	}
	return level, key
}

// tpStatus — статус для бейджа панели.
type tpStatus struct {
	Level string `json:"level"` // checking | ok | warn | bad | offline | idle
	Key   string `json:"key"`   // ключ подписи в strings
	TS    string `json:"ts"`    // «15:04» — к чему относится статус
	Title string `json:"title"` // подробность для всплывающей подсказки
}

// panelStatus — статус панели из снимка: идёт проверка → последняя
// проверка с ошибкой → нет данных → уровень последнего удачного замера.
func panelStatus(d trayPanelData) tpStatus {
	switch {
	case d.Checking:
		return tpStatus{Level: "checking", Key: "checking"}
	case d.Err != "":
		return tpStatus{Level: "offline", Key: "st_err", TS: d.ErrTS, Title: d.Err}
	case !d.Has:
		return tpStatus{Level: "idle", Key: "st_idle"}
	}
	lvl, key := qualityLevel(d.Down, d.Ping, d.Loss, d.Bad, d.Good)
	ts := d.TS
	if len(ts) > 5 {
		ts = ts[:5]
	}
	return tpStatus{Level: lvl, Key: key, TS: ts}
}
