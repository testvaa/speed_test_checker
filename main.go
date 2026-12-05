package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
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
	rateStrikes atomic.Int32  // подряд 429 от Cloudflare (для паузы автопроверок)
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
	flag.Parse()

	cfg, cfgPath := LoadConfig(!*once && !*netmon)
	SetLang(cfg.Lang)

	if *once {
		runOnce(cfg)
		return
	}
	if *netmon {
		runNetMonTest(cfgPath)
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
		return agentMeta{
			Interval: a.cfg.IntervalMin,
			DownMB:   a.cfg.DownloadMB,
			UpMB:     a.cfg.UploadMB,
			RateMs:   a.cfg.NetRateMs,
		}
	})
	a.agent.SetActions(AgentActions{
		RunCheck:      a.runNow,
		SetInterval:   func(m int) int { a.setInterval(m); return a.cfg.IntervalMin },
		SetDownloadMB: func(v int) int { a.setDownloadMB(v); return a.cfg.DownloadMB },
		SetUploadMB:   func(v int) int { a.setUploadMB(v); return a.cfg.UploadMB },
		SetLimits: func(b, g float64) (float64, float64) {
			a.setLimits(b, g)
			return a.cfg.BadMbps, a.cfg.GoodMbps
		},
		SetNetRate: func(ms int) int { a.setNetRate(ms); return a.cfg.NetRateMs },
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
	a.dash.autoStartGet = a.cfg.AutoStartEnabled
	a.dash.onInstallUpdate = a.applyUpdate
	a.dash.onCancelUpdate = a.cancelUpdate
	a.dash.Start()
	cleanupUpdateFiles() // хвосты прошлых обновлений (.old/.new)
	systray.Run(a.onReady, func() {
		a.netMon.Save()
		a.agent.Stop() // при выходе останавливаем llama-server
		a.watch.Stop()
		a.upd.Stop()     // и закачку обновления, если она шла
		a.netDiag.Stop() // и диагностику сети, если она шла
	})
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
		a.checkUpdates, a.setAutoUpdate, a.setAutostart, a.applyUpdate)
	a.ui.dashURL = a.dash.URL()
	a.ui.build()
	a.ui.updateChanged(a.upd.Snapshot()) // состояние «Обновить и перезапустить»
	go a.safeLoop("loop", a.loop)
	go a.safeLoop("netLoop", a.netLoop)
	a.upd.Start() // фоновая проверка обновлений (при включённом автообновлении)
}

// safeLoop защищает фоновые циклы: паника не убьёт молча весь процесс,
// а попадёт в app_debug.log рядом с конфигом.
func (a *app) safeLoop(name string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("%s: паника: %v\n%s", name, r, debug.Stack())
			fmt.Fprintln(os.Stderr, msg)
			if log, err := os.OpenFile(filepath.Join(filepath.Dir(a.cfgPath), "app_debug.log"),
				os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				t := time.Now().Format("2006-01-02 15:04:05")
				fmt.Fprintf(log, "%s %s\n", t, msg)
				log.Close()
			}
			go a.safeLoop(name, f) // перезапустить цикл
		}
	}()
	f()
}

// netLoop — постоянный монитор трафика: опрос счётчиков с частотой
// cfg.NetRateMs (селектор «обновление» на дашборде; по умолчанию 2 с).
func (a *app) netLoop() {
	rate := func() time.Duration {
		return time.Duration(nearestNetRateMs(a.cfg.NetRateMs)) * time.Millisecond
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
	return m
}

// waitInterval ждёт заданный интервал (с паузой после 429); прерывается
// досрочно по «проверить сейчас» и пересчитывается при смене интервала.
func (a *app) waitInterval() {
	for {
		strikes := int(a.rateStrikes.Load())
		wait := time.Duration(backoffMinutes(a.cfg.IntervalMin, strikes)) * time.Minute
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

func (a *app) setInterval(min int) {
	if min == a.cfg.IntervalMin {
		return
	}
	a.rateStrikes.Store(0) // пользователь сменил темп — паузу снимаем
	a.cfg.IntervalMin = min
	a.saveCfg()
	a.ui.intervalChanged(min)
	a.dash.SetInterval(min)
	select {
	case a.reset <- struct{}{}:
	default:
	}
}

func (a *app) setDownloadMB(mb int) {
	if mb == a.cfg.DownloadMB {
		return
	}
	a.cfg.DownloadMB = mb
	a.saveCfg()
	a.ui.downloadMBChanged(mb)
}

func (a *app) setUploadMB(mb int) {
	if mb == a.cfg.UploadMB {
		return
	}
	a.cfg.UploadMB = mb
	a.saveCfg()
	a.ui.uploadMBChanged(mb)
}

// setLimits принимает новые границы зон; если «плохо» налегает на «хорошо»,
// подтягивает вторую границу до ближайшего разумного пресета.
func (a *app) setLimits(bad, good float64) {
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
	if bad == a.cfg.BadMbps && good == a.cfg.GoodMbps {
		return
	}
	a.cfg.BadMbps = bad
	a.cfg.GoodMbps = good
	a.saveCfg()
	a.ui.limitsChanged(bad, good)
	a.dash.SetLimits(bad, good)
	a.agent.SetLimits(bad, good)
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

func (a *app) setNotifyMode(mode string) {
	if mode == a.cfg.NotifyMode {
		return
	}
	a.cfg.NotifyMode = mode
	a.saveCfg()
	a.ui.notifyModeChanged(mode)
}

// checkUpdates — «Проверить обновления» из трея или дашборда.
func (a *app) checkUpdates() {
	a.upd.Check(true)
}

// setAutoUpdate переключает автообновление (трей и дашборд).
func (a *app) setAutoUpdate(on bool) {
	if on == a.cfg.AutoUpdateEnabled() {
		if a.ui != nil {
			a.ui.autoUpdateChanged(on) // галочку всё равно выставим
		}
		return
	}
	a.cfg.SetAutoUpdate(on)
	a.saveCfg()
	a.upd.SetAuto(on)
	if a.ui != nil {
		a.ui.autoUpdateChanged(on)
	}
}

// reconcileAutostart приводит пункт автозапуска в реестре к config.json:
// включён — убедиться, что запись есть (путь к exe мог смениться после
// переезда папки), выключен — убедиться, что записи нет. Ошибки молча
// игнорируются: реестр поправится при следующем переключении галочки.
func reconcileAutostart(cfg *Config) {
	_ = autostartSet(cfg.AutoStartEnabled())
}

// setAutostart переключает автозапуск при старте Windows (трей и дашборд).
func (a *app) setAutostart(on bool) {
	if on == a.cfg.AutoStartEnabled() {
		if a.ui != nil {
			a.ui.autostartChanged(on) // галочку всё равно выставим
		}
		return
	}
	if err := autostartSet(on); err != nil {
		// не вышло — возвращаем галочку в прежнее состояние
		if a.ui != nil {
			a.ui.autostartChanged(!on)
		}
		return
	}
	a.cfg.SetAutoStart(on)
	a.saveCfg()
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
	if lang != a.cfg.Lang {
		a.cfg.Lang = lang
		a.saveCfg()
	}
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
	if ms != a.cfg.NetRateMs {
		a.cfg.NetRateMs = ms
		a.saveCfg()
	}
	a.dash.SetNetRate(ms)
	select {
	case a.netReset <- struct{}{}:
	default:
	}
}

func (a *app) saveCfg() {
	if err := a.cfg.Save(a.cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, T("cfg_save_err", a.cfgPath, err))
	}
}

func (a *app) check() {
	if !a.running.CompareAndSwap(false, true) {
		return // предыдущая проверка ещё идёт
	}
	defer a.running.Store(false)

	a.ui.setChecking(true)
	a.dash.SetChecking(true)
	res := RunCheck(a.cfg, func(phase string, frac float64) {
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
	a.notif.apply(res, a.cfg)
	a.dash.ApplyResult(res)
}

// runOnce — режим -once: полный отчёт в консоль.
func runOnce(cfg *Config) {
	attachConsole()
	fmt.Println(T("once_intro"))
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
		"──── Speed Test Tray (Cloudflare) ────",
		fmt.Sprintf(T("rep_down"), res.DownloadMbps, truncMark(res)),
		fmt.Sprintf(T("rep_up"), res.UploadMbps),
		fmt.Sprintf(T("rep_ping"), res.PingMs, res.PingDownMs, res.PingUpMs),
		fmt.Sprintf(T("rep_jitter"), res.JitterMs),
		fmt.Sprintf(T("rep_loss"), res.LossPct),
		fmt.Sprintf("IP:          %s (%s)", res.ClientIP, res.IPVersion),
		fmt.Sprintf(T("rep_net"), res.Network, res.ASN),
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
