package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
)

//go:embed icons
var iconFS embed.FS

// iconBytes отдаёт иконку трея: Windows ожидает ICO, macOS/Linux — PNG
// (на них ICO не отображается).
func iconBytes(name string) []byte {
	ext := ".ico"
	if runtime.GOOS != "windows" {
		ext = ".png"
	}
	b, err := iconFS.ReadFile("icons/" + name + ext)
	if err != nil {
		return nil
	}
	return b
}

// workingFrames — кадры анимации «идёт проверка» (заполняется в build).
var workingFrames [][]byte

// workingSeq — порядок кадров «туда-обратно» для эффекта свипа стрелки.
var workingSeq = []int{0, 1, 2, 3, 4, 5, 6, 7, 6, 5, 4, 3, 2, 1}

// интервалы, доступные в меню (минуты).
var intervalChoices = []int{1, 5, 10, 15, 30, 60}

// объёмы теста и границы зон, доступные в меню «Настройки».
var downloadChoices = []int{5, 10, 25, 50, 100}    // МБ
var uploadChoices = []int{2, 5, 10, 25, 50}        // МБ
var badChoices = []float64{3, 5, 10, 15, 25}       // плохо, если ниже (Мбит/с)
var goodChoices = []float64{25, 50, 100, 250, 500} // хорошо, если выше (Мбит/с)

// TrayUI — меню трея и его обновление по результатам проверок.
type TrayUI struct {
	cfg     *Config
	cfgPath string

	items   map[string]*systray.MenuItem
	menuRun *systray.MenuItem
	menuInt map[int]*systray.MenuItem

	menuDL     map[int]*systray.MenuItem     // объём загрузки
	menuUL     map[int]*systray.MenuItem     // объём отдачи
	menuBad    map[float64]*systray.MenuItem // граница «плохо»
	menuGood   map[float64]*systray.MenuItem // граница «хорошо»
	menuNotif  map[string]*systray.MenuItem  // режим уведомлений
	menuLang   map[string]*systray.MenuItem  // язык интерфейса
	menuDLP    *systray.MenuItem
	menuULP    *systray.MenuItem
	menuBadP   *systray.MenuItem
	menuGoodP  *systray.MenuItem
	menuNotifP *systray.MenuItem
	mTraffic   *systray.MenuItem
	mZones     *systray.MenuItem
	menuProv   map[string]*systray.MenuItem // сервис замера
	menuProvP  *systray.MenuItem

	// обновления: строка версии, проверка, тумблер, перезапуск
	mUpdCheck  *systray.MenuItem
	mUpdAuto   *systray.MenuItem
	mUpdApply  *systray.MenuItem
	mAutoStart *systray.MenuItem // «запускать при старте Windows» (только Windows)
	last       *Result           // последний результат; под stateMu

	// реестр заголовков для смены языка без пересборки меню
	retitles []retitle

	// состояние монитора трафика + признак «идёт проверка»
	stateMu   sync.Mutex
	net       NetSnapshot
	checking  bool
	phase     string  // фаза текущей проверки (meta/ping/download/upload/loss)
	phaseFrac float64 // доля фазы 0..1
	lastOK    *Result // последний удачный замер (панель показывает его при ошибке)

	// пауза автопроверок после 429 (пункт в блоке последнего теста)
	pauseItem *systray.MenuItem
	pauseOn   bool // под stateMu
	pauseAt   time.Time

	// адрес веб-дашборда; пустая строка — сервер не поднялся
	dashURL string

	// анимация «идёт проверка»
	animMu   sync.Mutex
	animStop chan struct{}

	// троттлинг обновлений прогресса в tooltip
	pgMu   sync.Mutex
	pgLast time.Time

	onRunNow     func()
	onInterval   func(min int)
	onDownloadMB func(mb int)
	onUploadMB   func(mb int)
	onLimits     func(bad, good float64)
	onNotifyMode func(mode string)
	onLang       func(lang string)
	onCheckUpd   func()
	onAutoUpd    func(bool)
	onAutoStart  func(bool)
	onApplyUpd   func()
	onStyle      func(graph bool) // вид панели: список/график (временный выбор)
	onProvider   func(id string)  // сервис замера (ставит main.go до build)
}

// retitle — пункт меню с функцией-заголовком: при смене языка refreshLang
// пробегает реестр и переставляет тексты (systray не умеет пересобирать меню).
type retitle struct {
	item  *systray.MenuItem
	title func() string
	tip   func() string // nil — tooltip не менять
}

// reg регистрирует заголовок пункта меню для обновления при смене языка.
func (u *TrayUI) reg(item *systray.MenuItem, title func() string, tip func() string) {
	u.retitles = append(u.retitles, retitle{item, title, tip})
}

// refreshLang перекрашивает меню после смены языка: статические пункты —
// из реестра, динамические — перерисовкой из кэша (u.last / u.net).
func (u *TrayUI) refreshLang() {
	for _, r := range u.retitles {
		r.item.SetTitle(r.title())
		if r.tip != nil {
			r.item.SetTooltip(r.tip())
		}
	}
	trayPanelRepaint() // панель перерисовывается на новом языке
	u.updateTraffic()
	u.stateMu.Lock()
	net, checking, last := u.net, u.checking, u.last
	u.stateMu.Unlock()
	u.updateNet(net)
	if checking {
		systray.SetTooltip(T("tray_checking"))
		return
	}
	if last != nil {
		u.apply(last)
	}
	systray.SetTooltip(u.tooltipText())
}

// langChanged обновляет галочки подменю языка и всё меню после смены языка.
func (u *TrayUI) langChanged(lang string) {
	for l, item := range u.menuLang {
		if l == lang {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.refreshLang()
}

func newTrayUI(cfg *Config, cfgPath string,
	onRunNow func(), onInterval func(int),
	onDownloadMB func(int), onUploadMB func(int), onLimits func(bad, good float64),
	onNotifyMode func(string), onLang func(string),
	onCheckUpd func(), onAutoUpd func(bool), onAutoStart func(bool), onApplyUpd func(),
	onStyle func(graph bool),
) *TrayUI {
	return &TrayUI{
		cfg:          cfg,
		cfgPath:      cfgPath,
		onRunNow:     onRunNow,
		onInterval:   onInterval,
		onDownloadMB: onDownloadMB,
		onUploadMB:   onUploadMB,
		onLimits:     onLimits,
		onNotifyMode: onNotifyMode,
		onLang:       onLang,
		onCheckUpd:   onCheckUpd,
		onAutoUpd:    onAutoUpd,
		onAutoStart:  onAutoStart,
		onApplyUpd:   onApplyUpd,
		onStyle:      onStyle,
	}
}

func (u *TrayUI) build() {
	u.items = map[string]*systray.MenuItem{}
	u.menuInt = map[int]*systray.MenuItem{}

	for i := 1; i <= 8; i++ {
		if b := iconBytes(fmt.Sprintf("working%d", i)); b != nil {
			workingFrames = append(workingFrames, b)
		}
	}

	systray.SetIcon(iconBytes("idle"))
	systray.SetTooltip(T("tray_preparing"))

	// Главная кнопка — первой строкой меню, с маркером, чтобы сразу бросалась в глаза.
	u.menuRun = systray.AddMenuItem(T("tray_run"), T("tray_run_tip"))
	u.reg(u.menuRun, func() string { return T("tray_run") }, func() string { return T("tray_run_tip") })
	go func() {
		for range u.menuRun.ClickedCh {
			if u.onRunNow != nil {
				u.onRunNow()
			}
		}
	}()

	// Веб-дашборд — если сервер поднялся, открываем в браузере.
	if u.dashURL != "" {
		dash := systray.AddMenuItem(T("tray_open_dash"), u.dashURL)
		u.reg(dash, func() string { return T("tray_open_dash") }, nil)
		go func() {
			for range dash.ClickedCh {
				openBrowser(u.dashURL)
			}
		}()
	}
	systray.AddSeparator()

	// Информационные строки намеренно НЕ блокируем: Windows рисует
	// заблокированные пункты бледно-серым, что плохо читается.
	// Блоки разделены заголовками-эмодзи: другого «цвета» в меню Windows нет.
	u.line("hdrTest", "tray_hdr_test")
	u.line("down", "tray_down")
	u.line("up", "tray_up")
	u.line("ping", "tray_ping")
	u.line("jitter", "tray_jitter")
	u.line("loss", "tray_loss")
	u.line("ip", "tray_ip")
	u.line("net", "tray_net")
	u.line("server", "tray_server")
	u.line("time", "tray_time")

	// строка «пауза после 429» — обычно скрыта; текст динамический,
	// поэтому свой retitle-колбэк, а не статичный line()
	u.pauseItem = systray.AddMenuItem(u.pauseTitle(), "")
	u.items["pause"] = u.pauseItem
	u.reg(u.pauseItem, u.pauseTitle, nil)
	u.pauseItem.Hide()
	systray.AddSeparator()

	// Постоянный монитор трафика.
	u.line("hdrNet", "tray_hdr_traffic")
	u.line("netNow", "tray_net_now")
	u.line("netDay", "tray_net_day")
	u.line("netMon", "tray_net_mon")
	systray.AddSeparator()

	sub := systray.AddMenuItem(T("tray_interval"), T("tray_interval_tip"))
	u.reg(sub, func() string { return T("tray_interval") }, func() string { return T("tray_interval_tip") })
	for _, m := range intervalChoices {
		choice := m
		item := sub.AddSubMenuItemCheckbox(
			T("tray_every_min", choice), "", choice == u.cfg.Snapshot().IntervalMin)
		u.reg(item, func() string { return T("tray_every_min", choice) }, nil)
		u.menuInt[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onInterval != nil {
					u.onInterval(choice)
				}
			}
		}()
	}

	u.buildSettings()

	systray.AddSeparator()

	quit := systray.AddMenuItem(T("tray_quit"), "")
	u.reg(quit, func() string { return T("tray_quit") }, nil)
	go func() {
		for range quit.ClickedCh {
			systray.Quit()
		}
	}()

	// Панель-виджет по левому клику (правый — системное меню как раньше):
	// своя отрисовка (traypanel_windows.go), живые данные раз в секунду.
	systray.SetOnTapped(func() { trayPanelToggle() })
	trayPanelSetProvider(u.panelData)
	trayPanelSetActions(trayPanelActions{
		onRun: func() {
			if u.onRunNow != nil {
				u.onRunNow()
			}
		},
		onDash: func() {
			if u.dashURL != "" {
				openBrowser(u.dashURL)
			}
		},
		onQuit:     func() { systray.Quit() },
		onInterval: u.onInterval,
		onDL:       u.onDownloadMB,
		onUL:       u.onUploadMB,
		onBad: func(v float64) {
			if u.onLimits != nil {
				u.onLimits(v, u.cfg.Snapshot().GoodMbps)
			}
		},
		onGood: func(v float64) {
			if u.onLimits != nil {
				u.onLimits(u.cfg.Snapshot().BadMbps, v)
			}
		},
		onNotif:     u.onNotifyMode,
		onLang:      u.onLang,
		onAutoStart: u.onAutoStart,
		onAutoUpd:   u.onAutoUpd,
		onStyle:     u.onStyle,
		onProv:      u.onProvider,
	})
}

// panelData — снимок для панели трея: настройки (под cfgMu), живой
// трафик, фаза проверки и последний результат (под stateMu).
func (u *TrayUI) panelData() trayPanelData {
	c := u.cfg.Snapshot()
	u.stateMu.Lock()
	net, checking, last := u.net, u.checking, u.last
	phase, frac := u.phase, u.phaseFrac
	lastOK := u.lastOK
	u.stateMu.Unlock()
	d := trayPanelData{
		Checking: checking,
		Phase:    phase, Frac: frac,
		Graph:   c.PanelGraph,
		NowDown: net.DownMbps, NowUp: net.UpMbps,
		DayDown: net.DayDown, DayUp: net.DayUp,
		MonDown: net.MonDown, MonUp: net.MonUp,
		Interval:  c.IntervalMin,
		Bad:       c.BadMbps,
		Good:      c.GoodMbps,
		DL:        c.DownloadMB,
		UL:        c.UploadMB,
		Notif:     c.NotifyMode,
		Prov:      c.Provider,
		Lang:      c.Lang,
		AutoStart: c.AutoStartEnabled(),
		AutoUpd:   c.AutoUpdateEnabled(),
	}
	// последний удачный замер показываем всегда (при ошибке — приглушённо),
	// сама ошибка — отдельным статусом «нет сети»
	if lastOK != nil {
		d.Has = true
		d.Down, d.Up = lastOK.DownloadMbps, lastOK.UploadMbps
		d.Ping, d.Jitter, d.Loss = lastOK.PingMs, lastOK.JitterMs, lastOK.LossPct
		d.IP = lastOK.ClientIP
		d.Net = lastOK.Network
		d.Server = strings.TrimSpace(lastOK.ServerCity)
		if lastOK.Colo != "" {
			d.Server = strings.TrimSpace(d.Server + " (" + lastOK.Colo + ")")
		}
		d.TS = lastOK.Timestamp.Format("15:04:05")
	}
	if last != nil && last.Err != "" {
		d.Err = last.Err
		d.ErrTS = last.Timestamp.Format("15:04")
	}
	return d
}

// line — информационная строка меню по ключу таблицы локализации.
func (u *TrayUI) line(key, tkey string) *systray.MenuItem {
	// Не Disable(): серый «недоступный» текст плохо читается. Пункт
	// остаётся обычным, но клики по нему ни к чему не приводят —
	// обработчик ClickedCh не регистрируется.
	item := systray.AddMenuItem(T(tkey), "")
	u.items[key] = item
	u.reg(item, func() string { return T(tkey) }, nil)
	return item
}

// buildSettings создаёт подменю «Настройки»: объёмы теста, зоны оценки,
// язык интерфейса и уведомления.
func (u *TrayUI) buildSettings() {
	u.menuDL = map[int]*systray.MenuItem{}
	u.menuUL = map[int]*systray.MenuItem{}
	u.menuBad = map[float64]*systray.MenuItem{}
	u.menuGood = map[float64]*systray.MenuItem{}

	setRoot := systray.AddMenuItem(T("tray_settings"), T("tray_settings_tip"))
	u.reg(setRoot, func() string { return T("tray_settings") }, func() string { return T("tray_settings_tip") })

	// Сервис замера: имена собственные, при смене языка меняется только ярлык.
	u.menuProv = map[string]*systray.MenuItem{}
	provTitle := func() string { return T("tray_prov", providerName(u.cfg.Snapshot().Provider)) }
	u.menuProvP = setRoot.AddSubMenuItem(provTitle(), T("tray_prov_tip"))
	u.reg(u.menuProvP, provTitle, func() string { return T("tray_prov_tip") })
	for _, id := range providerIDs {
		choice := id
		item := u.menuProvP.AddSubMenuItemCheckbox(providerName(choice), T(providerHintKey(choice)),
			choice == u.cfg.Snapshot().Provider)
		u.reg(item, func() string { return providerName(choice) }, func() string { return T(providerHintKey(choice)) })
		u.menuProv[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onProvider != nil {
					u.onProvider(choice)
				}
			}
		}()
	}

	u.mTraffic = setRoot.AddSubMenuItem(u.trafficTitle(), "")
	u.reg(u.mTraffic, u.trafficTitle, nil)

	u.menuDLP = setRoot.AddSubMenuItem(T("tray_dl_vol", u.cfg.Snapshot().DownloadMB), "")
	u.reg(u.menuDLP, func() string { return T("tray_dl_vol", u.cfg.Snapshot().DownloadMB) }, nil)
	for _, v := range downloadChoices {
		choice := v
		item := u.menuDLP.AddSubMenuItemCheckbox(T("tray_mb", choice), "", choice == u.cfg.Snapshot().DownloadMB)
		u.reg(item, func() string { return T("tray_mb", choice) }, nil)
		u.menuDL[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onDownloadMB != nil {
					u.onDownloadMB(choice)
				}
			}
		}()
	}

	u.menuULP = setRoot.AddSubMenuItem(T("tray_ul_vol", u.cfg.Snapshot().UploadMB), "")
	u.reg(u.menuULP, func() string { return T("tray_ul_vol", u.cfg.Snapshot().UploadMB) }, nil)
	for _, v := range uploadChoices {
		choice := v
		item := u.menuULP.AddSubMenuItemCheckbox(T("tray_mb", choice), "", choice == u.cfg.Snapshot().UploadMB)
		u.reg(item, func() string { return T("tray_mb", choice) }, nil)
		u.menuUL[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onUploadMB != nil {
					u.onUploadMB(choice)
				}
			}
		}()
	}

	// Зоны оценки: красный ниже bad, жёлтый между bad и good, зелёный ≥ good.
	u.mZones = setRoot.AddSubMenuItem(u.zonesTitle(), "")
	u.reg(u.mZones, u.zonesTitle, nil)

	u.menuBadP = setRoot.AddSubMenuItem(T("tray_bad_below", u.cfg.Snapshot().BadMbps), "")
	u.reg(u.menuBadP, func() string { return T("tray_bad_below", u.cfg.Snapshot().BadMbps) }, nil)
	for _, v := range badChoices {
		choice := v
		item := u.menuBadP.AddSubMenuItemCheckbox(T("tray_mbps", choice), "", choice == u.cfg.Snapshot().BadMbps)
		u.reg(item, func() string { return T("tray_mbps", choice) }, nil)
		u.menuBad[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onLimits != nil {
					u.onLimits(choice, u.cfg.Snapshot().GoodMbps)
				}
			}
		}()
	}

	u.menuGoodP = setRoot.AddSubMenuItem(T("tray_good_above", u.cfg.Snapshot().GoodMbps), "")
	u.reg(u.menuGoodP, func() string { return T("tray_good_above", u.cfg.Snapshot().GoodMbps) }, nil)
	for _, v := range goodChoices {
		choice := v
		item := u.menuGoodP.AddSubMenuItemCheckbox(T("tray_mbps", choice), "", choice == u.cfg.Snapshot().GoodMbps)
		u.reg(item, func() string { return T("tray_mbps", choice) }, nil)
		u.menuGood[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onLimits != nil {
					u.onLimits(u.cfg.Snapshot().BadMbps, choice)
				}
			}
		}()
	}

	// Язык интерфейса: ярлык подменю двуязычный, пункты — имена собственные,
	// поэтому при смене языка их пересобирать не нужно.
	u.menuLang = map[string]*systray.MenuItem{}
	langRoot := setRoot.AddSubMenuItem(T("tray_lang"), "")
	for _, l := range []string{LangRu, LangEn} {
		choice := l
		label := "English"
		if choice == LangRu {
			label = "Русский"
		}
		item := langRoot.AddSubMenuItemCheckbox(label, "", choice == Lang())
		u.menuLang[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onLang != nil {
					u.onLang(choice)
				}
			}
		}()
	}

	// Режим уведомлений о завершении проверок.
	u.menuNotif = map[string]*systray.MenuItem{}
	u.menuNotifP = setRoot.AddSubMenuItem(T("tray_notif", notifyLabel(u.cfg.Snapshot().NotifyMode)), "")
	u.reg(u.menuNotifP, func() string { return T("tray_notif", notifyLabel(u.cfg.Snapshot().NotifyMode)) }, nil)
	for _, mode := range []string{"all", "problems", "off"} {
		choice := mode
		item := u.menuNotifP.AddSubMenuItemCheckbox(notifyLabel(choice), "", choice == u.cfg.Snapshot().NotifyMode)
		u.reg(item, func() string { return notifyLabel(choice) }, nil)
		u.menuNotif[choice] = item
		go func() {
			for range item.ClickedCh {
				if u.onNotifyMode != nil {
					u.onNotifyMode(choice)
				}
			}
		}()
	}

	// Обновления: текущая версия, проверка, тумблер автообновления.
	// «Обновить и перезапустить» скрыт до состояния ready.
	setRoot.AddSeparator()
	verLine := setRoot.AddSubMenuItem(T("tray_version", version), "")
	u.reg(verLine, func() string { return T("tray_version", version) }, nil)
	go func() {
		for range verLine.ClickedCh {
			openBrowser(landingURL) // клик по версии — открыть лендинг
		}
	}()

	u.mUpdCheck = setRoot.AddSubMenuItem(T("tray_upd_check"), "")
	u.reg(u.mUpdCheck, func() string { return T("tray_upd_check") }, nil)
	go func() {
		for range u.mUpdCheck.ClickedCh {
			if u.onCheckUpd != nil {
				u.onCheckUpd()
			}
		}
	}()

	u.mUpdAuto = setRoot.AddSubMenuItemCheckbox(T("tray_upd_auto"), "", u.cfg.Snapshot().AutoUpdateEnabled())
	u.reg(u.mUpdAuto, func() string { return T("tray_upd_auto") }, nil)
	go func() {
		for range u.mUpdAuto.ClickedCh {
			if u.onAutoUpd != nil {
				u.onAutoUpd(!u.cfg.Snapshot().AutoUpdateEnabled())
			}
		}
	}()

	// Автозапуск при старте Windows: только на Windows (пункт в HKCU Run).
	if runtime.GOOS == "windows" {
		u.mAutoStart = setRoot.AddSubMenuItemCheckbox(T("tray_autostart"), "", u.cfg.Snapshot().AutoStartEnabled())
		u.reg(u.mAutoStart, func() string { return T("tray_autostart") }, nil)
		go func() {
			for range u.mAutoStart.ClickedCh {
				if u.onAutoStart != nil {
					u.onAutoStart(!u.cfg.Snapshot().AutoStartEnabled())
				}
			}
		}()
	}

	u.mUpdApply = setRoot.AddSubMenuItem(T("tray_upd_install"), "")
	u.reg(u.mUpdApply, func() string { return T("tray_upd_install") }, nil)
	u.mUpdApply.Hide()
	go func() {
		for range u.mUpdApply.ClickedCh {
			if u.onApplyUpd != nil {
				u.onApplyUpd() // клик по пункту и есть подтверждение перезапуска
			}
		}
	}()
}

// updateChanged показывает/прячет «Обновить и перезапустить» по состоянию.
func (u *TrayUI) updateChanged(s updateState) {
	if u.mUpdApply == nil {
		return
	}
	if s.State == updReady {
		u.mUpdApply.Show()
	} else {
		u.mUpdApply.Hide()
	}
}

// autoUpdateChanged перекладывает галочку автообновления.
func (u *TrayUI) autoUpdateChanged(on bool) {
	if u.mUpdAuto == nil {
		return
	}
	if on {
		u.mUpdAuto.Check()
	} else {
		u.mUpdAuto.Uncheck()
	}
}

// autostartChanged перекладывает галочку автозапуска (после удачного или
// неудавшегося переключения — пункт меню должен отражать реальное состояние).
func (u *TrayUI) autostartChanged(on bool) {
	if u.mAutoStart == nil {
		return
	}
	if on {
		u.mAutoStart.Check()
	} else {
		u.mAutoStart.Uncheck()
	}
}

func notifyLabel(mode string) string {
	switch mode {
	case "problems":
		return T("notif_problems")
	case "off":
		return T("notif_off")
	default:
		return T("notif_all")
	}
}

// notifyModeChanged обновляет меню после смены режима уведомлений.
func (u *TrayUI) notifyModeChanged(mode string) {
	for m, item := range u.menuNotif {
		if m == mode {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.menuNotifP.SetTitle(T("tray_notif", notifyLabel(mode)))
}

// trafficTitle — примерный трафик одной проверки (объёмы + пробы). У M-Lab
// тест по времени, объём зависит от скорости канала.
func (u *TrayUI) trafficTitle() string {
	c := u.cfg.Snapshot()
	if c.Provider == provMLab {
		return T("tray_traffic_mlab")
	}
	return T("tray_traffic_per_check", c.DownloadMB+c.UploadMB+1)
}

// providerChanged перекладывает галочку сервиса замера.
func (u *TrayUI) providerChanged(id string) {
	for p, item := range u.menuProv {
		if p == id {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.menuProvP.SetTitle(T("tray_prov", providerName(id)))
	u.updateTraffic()
}

func (u *TrayUI) updateTraffic() {
	u.mTraffic.SetTitle(u.trafficTitle())
}

// downloadMBChanged обновляет меню после смены объёма загрузки.
func (u *TrayUI) downloadMBChanged(mb int) {
	for v, item := range u.menuDL {
		if v == mb {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.menuDLP.SetTitle(T("tray_dl_vol", mb))
	u.updateTraffic()
}

// uploadMBChanged обновляет меню после смены объёма отдачи.
func (u *TrayUI) uploadMBChanged(mb int) {
	for v, item := range u.menuUL {
		if v == mb {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.menuULP.SetTitle(T("tray_ul_vol", mb))
	u.updateTraffic()
}

// zonesTitle — строка-подсказка с текущими зонами оценки.
func (u *TrayUI) zonesTitle() string {
	return T("tray_zones", u.cfg.Snapshot().BadMbps, u.cfg.Snapshot().BadMbps, u.cfg.Snapshot().GoodMbps, u.cfg.Snapshot().GoodMbps)
}

// limitsChanged обновляет меню зон и перекрашивает иконку по новым границам.
func (u *TrayUI) limitsChanged(bad, good float64) {
	for v, item := range u.menuBad {
		if v == bad {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	for v, item := range u.menuGood {
		if v == good {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
	u.menuBadP.SetTitle(T("tray_bad_below", bad))
	u.menuGoodP.SetTitle(T("tray_good_above", good))
	u.mZones.SetTitle(u.zonesTitle())
	u.stateMu.Lock()
	last := u.last
	u.stateMu.Unlock()
	if last != nil {
		u.apply(last)
	}
}

func (u *TrayUI) setLine(key, format string, a ...any) {
	if item, ok := u.items[key]; ok {
		item.SetTitle(fmt.Sprintf(format, a...))
	}
}

// pauseTitle — подпись пункта паузы (для refreshLang время не теряется).
func (u *TrayUI) pauseTitle() string {
	u.stateMu.Lock()
	defer u.stateMu.Unlock()
	if !u.pauseOn || u.pauseAt.IsZero() {
		return T("tray_pause_none")
	}
	ts := u.pauseAt.Format("15:04")
	if u.pauseAt.Sub(time.Now()) > 24*time.Hour {
		ts = u.pauseAt.Format("02.01 15:04") // пауза ушла на следующие сутки
	}
	return T("tray_pause", ts)
}

// SetRatePause показывает/прячет строку «пауза после 429» в трее.
func (u *TrayUI) SetRatePause(pause bool, next time.Time) {
	u.stateMu.Lock()
	u.pauseOn, u.pauseAt = pause, next
	u.stateMu.Unlock()
	if pause {
		u.pauseItem.SetTitle(u.pauseTitle())
		u.pauseItem.Show()
	} else {
		u.pauseItem.Hide()
	}
}

// setChecking включает/выключает анимацию «идёт проверка».
func (u *TrayUI) setChecking(v bool) {
	u.stateMu.Lock()
	u.checking = v
	u.phase, u.phaseFrac = "", 0
	u.stateMu.Unlock()
	trayPanelRepaint()
	if v {
		u.menuRun.Disable()
		systray.SetTooltip(T("tray_checking"))
		go u.animate()
		return
	}
	u.menuRun.Enable()
	u.stopAnim()
}

// updateNet выводит текущие скорости и накопленные объёмы в меню и tooltip.
func (u *TrayUI) updateNet(s NetSnapshot) {
	u.stateMu.Lock()
	u.net = s
	checking := u.checking
	u.stateMu.Unlock()

	u.setLine("netNow", T("tray_net_now_f"), s.DownMbps, s.UpMbps)
	u.setLine("netDay", T("tray_net_day_f"), fmtBytes(s.DayDown), fmtBytes(s.DayUp))
	u.setLine("netMon", T("tray_net_mon_f"), monthName(time.Now()), fmtBytes(s.MonDown), fmtBytes(s.MonUp))
	if !checking {
		systray.SetTooltip(u.tooltipText())
	}
}

// tooltipText — сводный tooltip: живые скорости + последний тест.
func (u *TrayUI) tooltipText() string {
	u.stateMu.Lock()
	s, last := u.net, u.last
	u.stateMu.Unlock()
	tip := fmt.Sprintf(T("tray_tip_base"),
		s.DownMbps, s.UpMbps, fmtBytes(s.DayDown), fmtBytes(s.DayUp))
	if last == nil {
		return tip
	}
	ts := last.Timestamp.Format("15:04")
	if last.Err != "" {
		return tip + fmt.Sprintf(T("tray_tip_err"), ts)
	}
	return tip + fmt.Sprintf(T("tray_tip_ok"),
		last.DownloadMbps, last.UploadMbps, last.PingMs, ts)
}

// animate гоняет кадры свипа стрелки, пока не закроют animStop.
func (u *TrayUI) animate() {
	u.animMu.Lock()
	if u.animStop != nil { // уже работает
		u.animMu.Unlock()
		return
	}
	stop := make(chan struct{})
	u.animStop = stop
	u.animMu.Unlock()

	defer u.stopAnim()
	if len(workingFrames) < 2 {
		return
	}
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-stop:
			return
		case <-t.C:
			systray.SetIcon(workingFrames[workingSeq[i%len(workingSeq)]])
		}
	}
}

func (u *TrayUI) stopAnim() {
	u.animMu.Lock()
	defer u.animMu.Unlock()
	if u.animStop != nil {
		close(u.animStop)
		u.animStop = nil
	}
}

// updateProgress показывает ход проверки в tooltip (троттлинг ~4 раза/с).
func (u *TrayUI) updateProgress(phase string, frac float64) {
	u.stateMu.Lock()
	u.phase, u.phaseFrac = phase, frac
	u.stateMu.Unlock()
	u.pgMu.Lock()
	if frac < 1 && time.Since(u.pgLast) < 250*time.Millisecond {
		u.pgMu.Unlock()
		return
	}
	u.pgLast = time.Now()
	u.pgMu.Unlock()

	pct := int(frac * 100)
	if pct > 100 {
		pct = 100
	}
	var label string
	switch phase {
	case "meta":
		label = T("prog_meta")
	case "ping":
		label = T("prog_ping", pct)
	case "download":
		label = T("prog_download", pct)
	case "upload":
		label = T("prog_upload", pct)
	case "loss":
		label = T("prog_loss", pct)
	default:
		label = phase
	}
	systray.SetTooltip("Speed Test Tray — " + label)
}

// intervalChanged обновляет галочки меню интервалов.
func (u *TrayUI) intervalChanged(min int) {
	for m, item := range u.menuInt {
		if m == min {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
}

// apply выводит результат проверки в тултип, меню и цвет иконки.
func (u *TrayUI) apply(res *Result) {
	u.stateMu.Lock()
	u.last = res
	if res.Err == "" {
		u.lastOK = res
	}
	u.stateMu.Unlock()
	cfg := u.cfg.Snapshot()
	ts := res.Timestamp.Format("15:04:05")

	if res.Err != "" {
		systray.SetIcon(iconBytes("bad"))
		systray.SetTooltip(u.tooltipText())
		u.setLine("down", T("tray_line_err"), truncate(res.Err, 56))
		for _, k := range []string{"up", "ping", "jitter", "loss", "ip", "net", "server"} {
			u.setLine(k, "—")
		}
		u.setLine("time", T("tray_line_time"), ts)
		return
	}

	// Цвет иконки — тот же расчёт, что у бейджа панели (qualityLevel):
	// скорость по зонам bad/good, плюс пинг и потери.
	icon, _ := qualityLevel(res.DownloadMbps, res.PingMs, res.LossPct, cfg.BadMbps, cfg.GoodMbps)
	systray.SetIcon(iconBytes(icon))
	systray.SetTooltip(u.tooltipText())

	u.setLine("down", T("tray_line_down"), res.DownloadMbps, truncMark(res))
	u.setLine("up", T("tray_line_up"), res.UploadMbps)
	u.setLine("ping", T("tray_line_ping"), res.PingMs, res.PingDownMs, res.PingUpMs)
	u.setLine("jitter", T("tray_line_jitter"), res.JitterMs)
	u.setLine("loss", T("tray_line_loss"), res.LossPct)
	u.setLine("ip", T("tray_line_ip"), res.ClientIP, res.IPVersion)
	// M-Lab не сообщает провайдера, LibreSpeed — не всегда номер AS
	switch {
	case res.Network == "":
		u.setLine("net", "%s", T("tray_net"))
	case res.ASN == 0:
		u.setLine("net", T("tray_line_net0"), res.Network)
	default:
		u.setLine("net", T("tray_line_net"), res.Network, res.ASN)
	}
	if res.Colo == "" {
		u.setLine("server", T("tray_line_server0"), res.ServerCity)
	} else {
		u.setLine("server", T("tray_line_server"), res.ServerCity, res.Colo)
	}
	u.setLine("time", T("tray_line_time"), ts)
}

func truncMark(res *Result) string {
	if res.Truncated {
		return T("tray_trunc")
	}
	return ""
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// notifier решает, какие тосты показывать, по режиму cfg.NotifyMode:
// "all" — после каждой проверки; "problems" — только ошибки и «плохая»
// зона, разово до восстановления; "off" — ничего.
type notifier struct {
	lowNotified bool
	dashURL     string             // клик по тосту и кнопка открывают дашборд
	series      func() []tpGraphPt // последние замеры для мини-графика
}

func (n *notifier) apply(res *Result, cfg *Config) {
	switch cfg.NotifyMode {
	case "off":
		return
	case "all":
		n.toastAlways(res, cfg)
	default:
		n.toastProblems(res, cfg)
	}
}

// toastTitleKey — заголовок тоста по ключу общего статуса (тот же расчёт,
// что у иконки трея и бейджа панели: скорость, пинг, потери).
var toastTitleKey = map[string]string{
	"st_ok":   "toast_good",
	"st_slow": "toast_norm",
	"st_bad":  "toast_bad",
	"st_ping": "toast_ping",
	"st_loss": "toast_loss",
}

// toastLevelIcon — иконка тоста по уровню статуса.
func toastLevelIcon(level string) string {
	switch level {
	case lvlBad:
		return "bad"
	case lvlWarn:
		return "warn"
	}
	return "ok"
}

// toastNum — скорость как в панели: от 100 — без дробной части.
func toastNum(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// toastAttrib — мелкая подпись: сеть · город сервера · время замера.
func toastAttrib(res *Result) string {
	var parts []string
	for _, p := range []string{res.Network, res.ServerCity} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	ts := res.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	return strings.Join(append(parts, ts.Format("15:04")), " · ")
}

// resultToast — тост с результатом: статус в заголовке, четыре показателя
// колонками, мини-график последних замеров, кнопка «Открыть дашборд».
// Штатный результат — без звука, проблема — со звуком.
func (n *notifier) resultToast(res *Result, cfg *Config) toastSpec {
	level, key := qualityLevel(res.DownloadMbps, res.PingMs, res.LossPct, cfg.BadMbps, cfg.GoodMbps)
	t := toastSpec{
		Title:    T(toastTitleKey[key]),
		IconName: toastLevelIcon(level),
		Cols: []toastCol{
			{toastNum(res.DownloadMbps), T("toast_c_down")},
			{toastNum(res.UploadMbps), T("toast_c_up")},
			{fmt.Sprintf("%.0f", res.PingMs), T("toast_c_ping")},
			{fmt.Sprintf("%.1f", res.LossPct), T("toast_c_loss")},
		},
		Attrib: toastAttrib(res),
		Launch: n.dashURL,
		Button: T("toast_btn_dash"),
		Silent: level == lvlOK,
	}
	if n.series != nil {
		t.Image = sparkFile(n.series())
	}
	return t
}

// errorToast — проверка не удалась: текст ошибки и время.
func (n *notifier) errorToast(res *Result) toastSpec {
	return toastSpec{
		Title:    T("toast_fail"),
		Lines:    [2]string{truncate(res.Err, 200)},
		IconName: "bad",
		Attrib:   time.Now().Format("15:04"),
		Launch:   n.dashURL,
		Button:   T("toast_btn_dash"),
	}
}

// toastAlways: уведомление после каждой проверки.
func (n *notifier) toastAlways(res *Result, cfg *Config) {
	if res.Err != "" {
		pushToastSpec(n.errorToast(res))
		return
	}
	pushToastSpec(n.resultToast(res, cfg))
}

// toastProblems: только ошибки и «плохая» скорость, повтор после восстановления.
func (n *notifier) toastProblems(res *Result, cfg *Config) {
	if res.Err != "" {
		if !n.lowNotified {
			n.lowNotified = true
			pushToastSpec(n.errorToast(res))
		}
		return
	}
	if res.DownloadMbps < cfg.BadMbps {
		if !n.lowNotified {
			n.lowNotified = true
			t := n.resultToast(res, cfg)
			t.Title, t.IconName, t.Silent = T("toast_bad"), "bad", false
			t.Lines[0] = fmt.Sprintf(T("toast_bad_body"), res.DownloadMbps, cfg.BadMbps)
			pushToastSpec(t)
		}
		return
	}
	n.lowNotified = false
}

// toastIconPath распаковывает встроенный PNG 256×256 во временный каталог и
// возвращает путь для тоста (пустая строка — показать без иконки). Имя файла
// с префиксом notify-, чтобы после обновления не подхватился старый кеш
// 32×32 иконок (Stat не перезаписывает существующий файл).
func toastIconPath(name string) string {
	dir := filepath.Join(os.TempDir(), "SpeedTestTray")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	p := filepath.Join(dir, "notify-"+name+".png")
	if _, err := os.Stat(p); err != nil {
		b, err := iconFS.ReadFile("icons/notify_" + name + ".png")
		if err != nil {
			return ""
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return ""
		}
	}
	return p
}
