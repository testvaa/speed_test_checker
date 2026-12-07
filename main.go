package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"fyne.io/systray"
)

// app связывает конфиг, трей и планировщик проверок.
type app struct {
	cfg     *Config
	cfgPath string

	trigger     chan struct{} // «проверить сейчас»
	reset       chan struct{} // интервал изменился — пересчитать ожидание
	netReset    chan struct{} // частота опроса сети изменилась
	running     atomic.Bool   // защита от наложения проверок
	rateStrikes atomic.Int32  // подряд 429 от сервиса замера (для паузы автопроверок)
	quietUntil  atomic.Int64  // unix-ms: после пробуждения ошибку сети не тостим
	ui          *TrayUI
	notif       notifier
	netMon      *NetMon
	watch       *WatchMon
	dash        *Dashboard
	agent       *Agent
	upd         *Updater
	netDiag     *NetDiag
	wifi        *WifiScan
}

// version — версия бинарника; релизная сборка прошивает её через
// -ldflags "-X main.version=vX.Y.Z" (см. .github/workflows/release.yml).
var version = "dev"

// landingURL — сайт-лендинг проекта (GitHub Pages): открывается по клику
// на версию в трее и на дашборде.
const landingURL = "https://testvaa.github.io/speed_test_checker/"

func main() {
	once := flag.Bool("once", false, T("flag_once"))
	netmon := flag.Bool("netmon", false, T("flag_netmon"))
	restarted := flag.Bool("restarted", false, "") // запуск рестартером после обновления
	prov := flag.String("provider", "", T("flag_provider"))
	flag.Parse()

	appLogInit(filepath.Dir(configPath()))
	cfg, cfgPath := LoadConfig(!*once && !*netmon)
	SetLang(cfg.Lang)

	if *once {
		if validProvider(*prov) { // разовая проверка другим сервисом, конфиг не меняется
			cfg.Provider = *prov
		}
		runOnce(cfg)
		return
	}
	if *netmon {
		runNetMonTest(cfgPath)
		return
	}

	// один экземпляр: второй запуск открывает дашборд первого и выходит.
	// После обновления старый процесс ещё может завершаться — ждём дольше.
	wait := 3 * time.Second
	if *restarted {
		wait = 15 * time.Second
	}
	if !singleInstanceAcquire(wait) {
		if b, err := os.ReadFile(dashURLPath(cfgPath)); err == nil && len(b) > 0 {
			openBrowser(string(b))
		}
		return
	}

	a := &app{
		cfg:      cfg,
		cfgPath:  cfgPath,
		trigger:  make(chan struct{}, 1),
		reset:    make(chan struct{}, 1),
		netReset: make(chan struct{}, 1),
		netMon:   NewNetMon(trafficPath(cfgPath)),
		watch:    NewWatchMon(watchPath(cfgPath)),
		dash:     NewDashboard(cfg, historyPath(cfgPath)),
	}
	reconcileAutostart(cfg) // реестр Run приводим к config.json (путь к exe мог смениться)
	a.agent = NewAgent(cfg, cfgPath)
	a.agent.SetProviders(a.dash.HistoryCopy, a.netMon.TrafficCopy)
	a.agent.SetWatchProvider(a.watch.List)
	a.agent.SetMetaProvider(func() agentMeta {
		c := a.cfg.Snapshot()
		return agentMeta{
			Interval: c.IntervalMin,
			DownMB:   c.DownloadMB,
			UpMB:     c.UploadMB,
			RateMs:   c.NetRateMs,
		}
	})
	a.agent.SetActions(AgentActions{
		RunCheck:      a.runNow,
		SetInterval:   func(m int) int { a.setInterval(m); return a.cfg.Snapshot().IntervalMin },
		SetDownloadMB: func(v int) int { a.setDownloadMB(v); return a.cfg.Snapshot().DownloadMB },
		SetUploadMB:   func(v int) int { a.setUploadMB(v); return a.cfg.Snapshot().UploadMB },
		SetLimits: func(b, g float64) (float64, float64) {
			a.setLimits(b, g)
			c := a.cfg.Snapshot()
			return c.BadMbps, c.GoodMbps
		},
		SetNetRate: func(ms int) int { a.setNetRate(ms); return a.cfg.Snapshot().NetRateMs },
		ExportArchive: func() (string, error) {
			p := filepath.Join(filepath.Dir(a.cfgPath),
				"speedtest-archive-"+time.Now().Format("2006-01-02_15-04")+".jsonl")
			return a.dash.ExportArchiveFile(p)
		},
		ImportArchive: a.dash.ImportArchiveFile,
		PingHost: func(h string) (string, error) {
			out, err := a.watch.PingHost(h, 4)
			a.agent.invalidateDigest()
			return out, err
		},
		WatchHost: func(h string, m int) (string, error) {
			out, err := a.watch.Watch(h, m)
			a.agent.invalidateDigest()
			return out, err
		},
		UnwatchHost: func(h string) (string, error) {
			out, err := a.watch.Unwatch(h)
			a.agent.invalidateDigest()
			return out, err
		},
		UnwatchAll: func() (string, error) {
			out, err := a.watch.UnwatchAll()
			a.agent.invalidateDigest()
			return out, err
		},
		TracertHost:  obsTracert,
		NslookupHost: obsNslookup,
		CheckPort:    obsCheckPort,
		NetUsers: func() (string, error) {
			return netUsersObs(a.dash.proc), nil
		},
	})
	a.dash.SetAgent(a.agent)
	a.dash.SetNetMon(a.netMon)
	a.dash.SetWatchMon(a.watch)
	a.watch.Start()
	a.upd = NewUpdater(cfg.AutoUpdateEnabled())
	a.upd.OnNotify(a.onUpdNotify)
	a.upd.OnChanged(func(s updateState) { // трей появится позже — nil-проверка внутри
		if a.ui != nil {
			a.ui.updateChanged(a.upd.Snapshot())
		}
		updPopPush(s) // плашка обновления у трея: прогресс/готово/ошибка
	})
	updPopOnCancel = a.upd.Cancel
	updPopOnApply = a.upd.Apply
	a.upd.OnRestart(func() { systray.Quit() })
	a.dash.SetUpdater(a.upd)
	a.netDiag = NewNetDiag()
	a.netDiag.SetHistory(a.dash.HistoryCopy)
	a.netDiag.SetBusy(a.dash.IsChecking)
	a.netDiag.SetOnFinish(a.agent.invalidateDigest) // сводка агента узнает о новой диагностике
	a.agent.SetNetDiagProvider(a.netDiag.DigestText)
	a.dash.SetNetDiag(a.netDiag)
	a.wifi = NewWifiScan()
	a.dash.SetWifi(a.wifi)
	a.dash.onRun = a.runNow
	a.dash.onNetRate = a.setNetRate
	a.dash.onLang = a.setLang
	a.dash.onCheckUpdates = a.checkUpdates
	a.dash.onToggleAuto = a.setAutoUpdate
	a.dash.onToggleAutostart = a.setAutostart
	a.dash.autoStartGet = func() bool { return a.cfg.Snapshot().AutoStartEnabled() }
	a.dash.onInstallUpdate = a.applyUpdate
	a.dash.onCancelUpdate = a.cancelUpdate
	a.dash.Start()
	if u := a.dash.URL(); u != "" {
		// адрес для второго запуска exe (он откроет этот дашборд и выйдет)
		_ = writeFileAtomic(dashURLPath(cfgPath), []byte(u), 0o644)
	}
	cleanupUpdateFiles() // хвосты прошлых обновлений (.old/.new)
	trayPanelSetPower(a.onSuspend, a.onResume)
	systray.Run(a.onReady, a.onExit)
}

// onExit — порядок выхода: сначала окно панели (WebView2 на своём потоке),
// затем фоновые задачи, сохранение данных и в конце HTTP-сервер. Каждый
// шаг ограничен по времени, чтобы выход не зависал.
func (a *app) onExit() {
	trayPanelClose(time.Second)
	a.netMon.Save()
	a.agent.Stop() // при выходе останавливаем llama-server
	a.watch.Stop()
	a.upd.Stop()     // и закачку обновления, если она шла
	a.netDiag.Stop() // и диагностику сети, если она шла
	a.dash.Shutdown(2 * time.Second)
	_ = os.Remove(dashURLPath(a.cfgPath))
	singleInstanceRelease()
}

// onSuspend — система засыпает: сохранить трафик и спрятать панель.
func (a *app) onSuspend() {
	a.netMon.Save()
	trayPanelHide()
}

// onResume — система проснулась: счётчики адаптеров могли обнулиться или
// смениться (другая сеть), а таймер интервала простоял весь сон. Новая
// базовая линия трафика и проверка через 20 с, когда поднимется сеть;
// ошибка в первые 2 минуты — без тоста (сеть ещё подключается).
func (a *app) onResume() {
	a.netMon.Rebaseline()
	a.quietUntil.Store(time.Now().Add(2 * time.Minute).UnixMilli())
	time.AfterFunc(20*time.Second, a.runNow)
}

// runNetMonTest — режим -netmon: показывает, что видит монитор трафика.
func runNetMonTest(cfgPath string) {
	attachConsole()
	m := NewNetMon(trafficPath(cfgPath))
	fmt.Println(T("netmon_intro"))
	for i := 0; i < 8; i++ {
		time.Sleep(2 * time.Second)
		m.Poll()
		s := m.Snapshot()
		fmt.Println(fmt.Sprintf(T("netmon_line"),
			(i+1)*2, s.DownMbps, s.UpMbps, fmtBytes(s.DayDown), fmtBytes(s.DayUp)))
	}
}

func (a *app) onReady() {
	a.ui = newTrayUI(a.cfg, a.cfgPath, a.runNow, a.setInterval,
		a.setDownloadMB, a.setUploadMB, a.setLimits, a.setNotifyMode, a.setLang,
		a.checkUpdates, a.setAutoUpdate, a.setAutostart, a.applyUpdate,
		a.setPanelStyle)
	a.ui.dashURL = a.dash.URL()
	a.ui.onProvider = a.setProvider
	// история замеров для варианта панели «График»: последние удачные замеры
	a.notif.dashURL = a.dash.URL()
	a.notif.series = a.graphSeries
	trayPanelSetSeries(a.graphSeries)
	a.ui.build()
	a.ui.updateChanged(a.upd.Snapshot()) // состояние «Обновить и перезапустить»
	// панель-флайаут: адрес страницы и разогрев WebView2 в фоне — левый
	// клик открывает панель мгновенно с первого раза
	trayPanelSetDashURL(a.dash.URL())
	trayPanelStartInit()
	go a.safeLoop("loop", a.loop)
	go a.safeLoop("netLoop", a.netLoop)
	a.upd.Start() // фоновая проверка обновлений (при включённом автообновлении)
}

// safeLoop защищает фоновые циклы: паника не убьёт молча весь процесс,
// а попадёт в app_debug.log рядом с конфигом.
func (a *app) safeLoop(name string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			appLogf("%s: паника: %v\n%s", name, r, debug.Stack())
			go a.safeLoop(name, f) // перезапустить цикл
		}
	}()
	f()
}

// netLoop — постоянный монитор трафика: опрос счётчиков с частотой
// cfg.NetRateMs (селектор «обновление» на дашборде; по умолчанию 2 с).
func (a *app) netLoop() {
	rate := func() time.Duration {
		return time.Duration(nearestNetRateMs(a.cfg.Snapshot().NetRateMs)) * time.Millisecond
	}
	t := time.NewTicker(rate())
	defer t.Stop()
	for {
		select {
		case <-t.C:
			a.netMon.Poll()
			snap := a.netMon.Snapshot()
			a.ui.updateNet(snap)
			a.dash.PushNet(snap)
		case <-a.netReset:
			t.Stop()
			t = time.NewTicker(rate())
		}
	}
}

// loop выполняет проверку сразу после старта, затем по интервалу.
func (a *app) loop() {
	a.check()
	for {
		a.waitInterval()
		a.check()
	}
}

// backoffMinutes — пауза автопроверок после 429: интервал × 3 за каждую
// ошибку подряд, не более ×9 и не более 4 часов. 0 ошибок — обычный
// интервал. Чистая функция, покрыта тестом (backoff_test.go).
func backoffMinutes(intervalMin, strikes int) int {
	if strikes <= 0 {
		return intervalMin
	}
	mult := 3 * strikes
	if mult > 9 {
		mult = 9
	}
	m := intervalMin * mult
	if m > 240 {
		m = 240
	}
	if m < intervalMin {
		m = intervalMin // пауза не бывает короче обычного интервала (>4 ч)
	}
	return m
}

// waitInterval ждёт заданный интервал (с паузой после 429); прерывается
// досрочно по «проверить сейчас» и пересчитывается при смене интервала.
func (a *app) waitInterval() {
	for {
		strikes := int(a.rateStrikes.Load())
		wait := time.Duration(backoffMinutes(a.cfg.Snapshot().IntervalMin, strikes)) * time.Minute
		// индикация: пауза после 429 — когда следующая автопроверка
		paused := strikes > 0
		next := time.Now().Add(wait)
		a.dash.SetRatePause(paused, next)
		if a.ui != nil {
			a.ui.SetRatePause(paused, next)
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
			return
		case <-a.trigger:
			timer.Stop()
			return
		case <-a.reset:
			timer.Stop()
		}
	}
}

func (a *app) runNow() {
	// во время диагностики сети замер не запускаем: нагрузка анализа
	// исказила бы оба результата (кнопка в дашборде в это время заблокирована)
	if a.netDiag != nil && a.netDiag.Running() {
		return
	}
	select {
	case a.trigger <- struct{}{}:
	default:
	}
}

// updateCfg меняет настройки под cfgMu: fn правит поля и возвращает true,
// если что-то изменилось, — тогда конфиг сохраняется (вне блокировки).
func (a *app) updateCfg(fn func(c *Config) bool) bool {
	cfgMu.Lock()
	changed := fn(a.cfg)
	cfgMu.Unlock()
	if changed {
		a.saveCfg()
	}
	return changed
}

// setPanelStyle — временный выбор вида панели из её настроек: список/график.
func (a *app) setPanelStyle(graph bool) {
	if !a.updateCfg(func(c *Config) bool {
		if c.PanelGraph == graph {
			return false
		}
		c.PanelGraph = graph
		return true
	}) {
		return
	}
	trayPanelRepaint()
}

func (a *app) setInterval(min int) {
	min = clampInt(min, 1, 1440) // как в Config.normalize
	if !a.updateCfg(func(c *Config) bool {
		if c.IntervalMin == min {
			return false
		}
		c.IntervalMin = min
		return true
	}) {
		return
	}
	a.rateStrikes.Store(0) // пользователь сменил темп — паузу снимаем
	a.ui.intervalChanged(min)
	a.dash.SetInterval(min)
	trayPanelRepaint()
	select {
	case a.reset <- struct{}{}:
	default:
	}
}

func (a *app) setDownloadMB(mb int) {
	mb = clampInt(mb, 1, 1024)
	if !a.updateCfg(func(c *Config) bool {
		if c.DownloadMB == mb {
			return false
		}
		c.DownloadMB = mb
		return true
	}) {
		return
	}
	a.ui.downloadMBChanged(mb)
	trayPanelRepaint()
}

func (a *app) setUploadMB(mb int) {
	mb = clampInt(mb, 1, 1024)
	if !a.updateCfg(func(c *Config) bool {
		if c.UploadMB == mb {
			return false
		}
		c.UploadMB = mb
		return true
	}) {
		return
	}
	a.ui.uploadMBChanged(mb)
	trayPanelRepaint()
}

// limitsFix — если «плохо» налегает на «хорошо», подтянуть вторую
// границу до ближайшего разумного пресета (чистая функция).
func limitsFix(bad, good float64) (float64, float64) {
	if bad >= good {
		if g := nextAbove(goodChoices, bad); g > 0 {
			good = g
		}
	}
	if good <= bad {
		if b := nextBelow(badChoices, good); b > 0 {
			bad = b
		}
	}
	return bad, good
}

// setLimits принимает новые границы зон; если «плохо» налегает на «хорошо»,
// подтягивает вторую границу до ближайшего разумного пресета.
func (a *app) setLimits(bad, good float64) {
	bad, good = limitsFix(bad, good)
	if !a.updateCfg(func(c *Config) bool {
		if c.BadMbps == bad && c.GoodMbps == good {
			return false
		}
		c.BadMbps, c.GoodMbps = bad, good
		return true
	}) {
		return
	}
	a.ui.limitsChanged(bad, good)
	a.dash.SetLimits(bad, good)
	a.agent.SetLimits(bad, good)
	trayPanelRepaint()
}

// nextAbove — наименьший пресет больше v (0, если такого нет).
func nextAbove(choices []float64, v float64) float64 {
	for _, c := range choices {
		if c > v {
			return c
		}
	}
	return 0
}

// nextBelow — наибольший пресет меньше v (0, если такого нет).
func nextBelow(choices []float64, v float64) float64 {
	var best float64
	for _, c := range choices {
		if c < v {
			best = c
		}
	}
	return best
}

// setProvider — сервис замера (трей и панель). Пауза после 429 относилась
// к прежнему сервису — снимаем её и пересчитываем ожидание.
func (a *app) setProvider(id string) {
	if !validProvider(id) {
		return
	}
	if !a.updateCfg(func(c *Config) bool {
		if c.Provider == id {
			return false
		}
		c.Provider = id
		return true
	}) {
		return
	}
	a.rateStrikes.Store(0)
	a.ui.providerChanged(id)
	a.dash.SetProvider(id)
	trayPanelRepaint()
	select {
	case a.reset <- struct{}{}:
	default:
	}
}

func (a *app) setNotifyMode(mode string) {
	switch mode {
	case "all", "problems", "off":
	default:
		return
	}
	if !a.updateCfg(func(c *Config) bool {
		if c.NotifyMode == mode {
			return false
		}
		c.NotifyMode = mode
		return true
	}) {
		return
	}
	a.ui.notifyModeChanged(mode)
	trayPanelRepaint()
}

// checkUpdates — «Проверить обновления» из трея или дашборда.
func (a *app) checkUpdates() {
	a.upd.Check(true)
}

// setAutoUpdate переключает автообновление (трей и дашборд).
func (a *app) setAutoUpdate(on bool) {
	if a.updateCfg(func(c *Config) bool {
		if c.AutoUpdateEnabled() == on {
			return false
		}
		c.SetAutoUpdate(on)
		return true
	}) {
		a.upd.SetAuto(on)
	}
	if a.ui != nil {
		a.ui.autoUpdateChanged(on) // галочку выставим в любом случае
	}
	trayPanelRepaint()
}

// reconcileAutostart приводит пункт автозапуска в реестре к config.json:
// включён — убедиться, что запись есть (путь к exe мог смениться после
// переезда папки), выключен — убедиться, что записи нет. Ошибки молча
// игнорируются: реестр поправится при следующем переключении галочки.
func reconcileAutostart(cfg *Config) {
	_ = autostartSet(cfg.Snapshot().AutoStartEnabled())
}

// setAutostart переключает автозапуск при старте Windows (трей и дашборд).
func (a *app) setAutostart(on bool) {
	defer trayPanelRepaint()
	if on == a.cfg.Snapshot().AutoStartEnabled() {
		if a.ui != nil {
			a.ui.autostartChanged(on) // галочку всё равно выставим
		}
		return
	}
	if err := autostartSet(on); err != nil {
		appLogf("autostart: %v", err)
		// не вышло — возвращаем галочку в прежнее состояние
		if a.ui != nil {
			a.ui.autostartChanged(!on)
		}
		return
	}
	a.updateCfg(func(c *Config) bool { c.SetAutoStart(on); return true })
	if a.ui != nil {
		a.ui.autostartChanged(on)
	}
}

// applyUpdate — «Обновить и перезапустить»: подмена exe и рестарт.
func (a *app) applyUpdate() {
	a.upd.Apply()
}

// cancelUpdate прерывает скачивание обновления.
func (a *app) cancelUpdate() {
	a.upd.Cancel()
}

// onUpdNotify переводит события апдейтера в тосты.
func (a *app) onUpdNotify(kind, ver string) {
	switch kind {
	case "uptodate":
		pushToast(T("upd_title"), T("toast_upd_uptodate"), "ok")
	case "available":
		pushToast(T("upd_title"), T("toast_upd_available", ver), "ok")
	case "ready":
		pushToast(T("upd_title"), T("toast_upd_ready", ver), "ok")
	case "error":
		pushToast(T("upd_title"), T("toast_upd_err"), "bad")
	}
}

// setLang меняет язык интерфейса: конфиг, глобальный i18n и меню трея.
func (a *app) setLang(lang string) {
	if lang != LangRu && lang != LangEn {
		return
	}
	a.updateCfg(func(c *Config) bool {
		if c.Lang == lang {
			return false
		}
		c.Lang = lang
		return true
	})
	SetLang(lang)
	a.agent.invalidateDigest() // сводка и промпт — на новом языке
	if a.ui != nil {
		a.ui.langChanged(lang)
	}
}

// setNetRate меняет частоту опроса сети/обновления живого графика
// (селектор «обновление» на дашборде).
func (a *app) setNetRate(ms int) {
	ms = nearestNetRateMs(ms)
	a.updateCfg(func(c *Config) bool {
		if c.NetRateMs == ms {
			return false
		}
		c.NetRateMs = ms
		return true
	})
	a.dash.SetNetRate(ms)
	select {
	case a.netReset <- struct{}{}:
	default:
	}
}

func (a *app) saveCfg() {
	if err := a.cfg.Save(a.cfgPath); err != nil {
		appLogf("%s", T("cfg_save_err", a.cfgPath, err))
	}
}

func (a *app) check() {
	if !a.running.CompareAndSwap(false, true) {
		return // предыдущая проверка ещё идёт
	}
	defer a.running.Store(false)

	cfg := a.cfg.Snapshot() // настройки на всю проверку — без гонок с панелью
	a.ui.setChecking(true)
	a.dash.SetChecking(true)
	res := RunCheck(&cfg, func(phase string, frac float64) {
		a.ui.updateProgress(phase, frac)
		a.dash.SetProgress(phase, frac)
	})
	a.ui.setChecking(false) // остановить анимацию до перекраски иконки
	a.dash.SetChecking(false)
	// подряд 429 → автопроверки уходят в паузу с нарастающим интервалом
	if res.Err != "" && res.RateLimited {
		a.rateStrikes.Add(1)
	} else {
		a.rateStrikes.Store(0)
	}
	a.ui.apply(res)
	a.dash.ApplyResult(res) // сначала история — мини-график тоста уже с этим замером
	trayPanelRepaint()
	// сразу после пробуждения сеть ещё поднимается: ошибку показываем
	// в трее и панели, но без тоста
	if res.Err == "" || time.Now().UnixMilli() >= a.quietUntil.Load() {
		a.notif.apply(res, &cfg)
	}
}

// graphSeries — последние удачные замеры (до 20) для графика панели и
// мини-графика в тосте.
func (a *app) graphSeries() []tpGraphPt {
	es := a.dash.HistoryCopy()
	const n = 20
	out := make([]tpGraphPt, 0, n)
	for i := len(es) - 1; i >= 0 && len(out) < n; i-- {
		if e := es[i]; e.Err == "" {
			out = append(out, tpGraphPt{Down: e.Down, Up: e.Up, TS: e.TS})
		}
	}
	slices.Reverse(out)
	return out
}

// runOnce — режим -once: полный отчёт в консоль.
func runOnce(cfg *Config) {
	attachConsole()
	fmt.Println(T("once_intro", providerName(cfg.Provider)))
	start := time.Now()
	var lastPhase string
	res := RunCheck(cfg, func(phase string, frac float64) {
		if phase != lastPhase || frac >= 1 {
			lastPhase = phase
			fmt.Printf("  %s…\n", phaseLabel(phase))
		}
	})
	if res.Err != "" {
		fmt.Fprintln(os.Stderr, T("once_err", res.Err))
		os.Exit(1)
	}
	fmt.Println(report(res, start))
}

func phaseLabel(phase string) string {
	switch phase {
	case "meta":
		return T("ph_meta")
	case "ping":
		return T("ph_ping")
	case "download":
		return T("ph_download")
	case "upload":
		return T("ph_upload")
	case "loss":
		return T("ph_loss")
	}
	return phase
}

func report(res *Result, start time.Time) string {
	lines := []string{
		"──── Speed Test Tray (" + providerName(res.Provider) + ") ────",
		fmt.Sprintf(T("rep_down"), res.DownloadMbps, truncMark(res)),
		fmt.Sprintf(T("rep_up"), res.UploadMbps),
		fmt.Sprintf(T("rep_ping"), res.PingMs, res.PingDownMs, res.PingUpMs),
		fmt.Sprintf(T("rep_jitter"), res.JitterMs),
		fmt.Sprintf(T("rep_loss"), res.LossPct),
		fmt.Sprintf("IP:          %s (%s)", res.ClientIP, res.IPVersion),
		repNet(res),
		fmt.Sprintf(T("rep_server"), res.ServerCity, res.Colo),
		fmt.Sprintf(T("rep_proto"), res.HTTPProtocol),
		fmt.Sprintf(T("rep_time"), time.Since(start).Round(time.Second)),
	}
	out := ""
	for _, l := range lines {
		out += l + "\n"
	}
	return out
}

// repNet — строка «Сеть» отчёта: без «(AS0)», если сервис не сообщил номер AS.
func repNet(res *Result) string {
	if res.ASN == 0 {
		return fmt.Sprintf(T("rep_net0"), res.Network)
	}
	return fmt.Sprintf(T("rep_net"), res.Network, res.ASN)
}
