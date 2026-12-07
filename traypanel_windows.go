//go:build windows

package main

// traypanel_windows.go — хост панели-флайаута у трея на WebView2.
// POPUP-окно (TOPMOST|TOOLWINDOW) с DWM-скруглением у иконки трея;
// содержимое — tray.html с локального сервера (тот же origin, что и API).
//
// Потоки. Всё, что касается окна и WebView2 (STA COM), выполняется только
// на потоке панели (LockOSThread + CoInitializeEx). Остальные потоки — в
// том числе поток systray, который зовёт trayPanelToggle синхронно из
// своей оконной процедуры, — лишь ставят флаги и шлют PostMessage. Поэтому
// клик по иконке никогда не ждёт инициализацию WebView2.
//
// DPI. Поток панели — Per-Monitor V2: окно в физических пикселях, текст
// чёткий на 125/150/175 %. Границы WebView2 — тоже в физических пикселях
// (режим библиотеки по умолчанию), масштаб страницы WebView2 берёт от
// монитора сам.
//
// Жизненный цикл: инстанс WebView2 создаётся один раз при старте (в фоне)
// и живёт между показами. Окно прячется при потере фокуса (WM_ACTIVATE и
// сторожевой таймер — на случай, если Windows не отдала фокус), по
// Escape (postMessage) и по повторному клику на иконку трея. Нет WebView2
// Runtime — левый клик открывает дашборд в браузере.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const (
	tpClassName  = "SpeedTestTrayPanelWV"
	tpW, tpH     = 340, 530 // логические пиксели (DIP); на низком экране урезается
	tpMargin     = 12       // отступ от края рабочей области, DIP
	tpTimerPin   = 1        // пере-закрепление topmost
	tpTimerTick  = 2        // пуш живых данных в страницу раз в секунду
	tpTimerWatch = 3        // сторож фокуса: панель не должна «залипнуть»
	tpWantTTL    = 5 * time.Second

	wmActivate   = 0x0006
	wmSize       = 0x0005
	wmTimer      = 0x0113
	wmDpiChg     = 0x02E0      // WM_DPICHANGED
	wmPosChg     = 0x0047      // WM_WINDOWPOSCHANGED
	wmPowerBcast = 0x0218      // WM_POWERBROADCAST
	pbtSuspend   = 0x0004      // PBT_APMSUSPEND
	pbtResumeAut = 0x0012      // PBT_APMRESUMEAUTOMATIC
	wmAppPush    = 0x0400 + 7  // пуш состояния (trayPanelRepaint)
	wmAppShow    = 0x0400 + 8  // показать у курсора (trayPanelToggle)
	wmAppHide    = 0x0400 + 9  // скрыть
	wmAppClose   = 0x0400 + 10 // выход приложения: разрушить окно
	waInactive   = 0
	swpNoZOrder  = 0x0004
	gaRoot       = 2
	dwmwaBorder  = 34         // DWMWA_BORDER_COLOR (Windows 11)
	tpBorderRGB  = 0x00342D2A // #2A2D34 как COLORREF 0x00BBGGRR
	tpBgRGB      = 0x001F1B19 // #191B1F — фон класса окна до первой отрисовки
)

var (
	procPostMessageW   = modUser32.NewProc("PostMessageW")
	procPostQuitMsg    = modUser32.NewProc("PostQuitMessage")
	procSetForegroundW = modUser32.NewProc("SetForegroundWindow")
	procGetForegroundW = modUser32.NewProc("GetForegroundWindow")
	procGetAncestor    = modUser32.NewProc("GetAncestor")
	procGetWndThreadID = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThread   = modUser32.NewProc("AttachThreadInput")
	procBringToTop     = modUser32.NewProc("BringWindowToTop")
	procGetCursorPos   = modUser32.NewProc("GetCursorPos")
	procMonFromPoint   = modUser32.NewProc("MonitorFromPoint")
	procGetMonInfoW    = modUser32.NewProc("GetMonitorInfoW")
	procKillTimer      = modUser32.NewProc("KillTimer")
	procDestroyWindow  = modUser32.NewProc("DestroyWindow")
	procGetDpiForMon   = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
	procSHAppBarMsg    = windows.NewLazySystemDLL("shell32.dll").NewProc("SHAppBarMessage")
	procCoInit         = windows.NewLazySystemDLL("ole32.dll").NewProc("CoInitializeEx")
	procCoUninit       = windows.NewLazySystemDLL("ole32.dll").NewProc("CoUninitialize")
	procGetCurrentTid  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentThreadId")
)

var (
	tpHwnd     atomic.Uintptr
	tpOnce     sync.Once
	tpVisible  atomic.Bool
	tpNavDone  atomic.Bool  // страница загрузилась — окно можно показывать
	tpFailed   atomic.Bool  // Runtime нет или инициализация не удалась
	tpWantShow atomic.Int64 // unix-ms клика «показать», 0 — не просили
	tpLastHide atomic.Int64 // unix-ms скрытия: защита от «открыть снова»
	tpShownAt  atomic.Int64 // unix-ms показа (для сторожа фокуса)
	tpDashURL  atomic.Value // string — адрес дашборда для Navigate и fallback
	tpChromium atomic.Pointer[edge.Chromium]
	tpClosed   chan struct{} // закрывается, когда поток панели завершился

	tpPowerMu      sync.Mutex
	tpOnSuspend    func()
	tpOnResume     func()
	tpCurX, tpCurY int32 // последняя точка показа (поток панели; для WM_DPICHANGED)
)

func init() { tpClosed = make(chan struct{}) }

// tpPhys — логическая величина в физических пикселях.
func tpPhys(v, dpi int32) int32 { return v * dpi / 96 }

func tpDashURLGet() string {
	u, _ := tpDashURL.Load().(string)
	return u
}

func tpPost(msg uintptr) {
	if hwnd := tpHwnd.Load(); hwnd != 0 {
		procPostMessageW.Call(hwnd, msg, 0, 0)
	}
}

// ── публичные точки входа (можно из любого потока) ──────────────────────

// trayPanelSetDashURL — адрес дашборда (зовёт main.go после Start сервера).
func trayPanelSetDashURL(url string) { tpDashURL.Store(url) }

// trayPanelSetPower — колбэки сна/пробуждения системы (WM_POWERBROADCAST
// приходит окну панели). Колбэки выполняются в отдельной горутине.
func trayPanelSetPower(onSuspend, onResume func()) {
	tpPowerMu.Lock()
	tpOnSuspend, tpOnResume = onSuspend, onResume
	tpPowerMu.Unlock()
}

// trayPanelStartInit — разогрев WebView2 в фоне, чтобы левый клик открывал
// панель мгновенно с первого раза.
func trayPanelStartInit() { tpOnce.Do(func() { go trayPanelThread() }) }

func trayPanelRepaint() {
	if tpVisible.Load() && tpNavDone.Load() {
		tpPost(wmAppPush)
	}
}

// trayPanelToggle — левый клик по иконке трея. Зовётся из оконной
// процедуры systray синхронно — поэтому только флаги и PostMessage.
func trayPanelToggle() {
	trayPanelStartInit()
	if tpVisible.Load() {
		tpPost(wmAppHide)
		return
	}
	// иконка трея: если панель только что спрятала себя сама (клик мимо
	// пришёлся на иконку), тот же клик не должен тут же открыть её обратно
	now := time.Now().UnixMilli()
	if now-tpLastHide.Load() < 400 {
		return
	}
	if tpFailed.Load() {
		tpFallback()
		return
	}
	tpWantShow.Store(now)
	tpPost(wmAppShow) // окна ещё нет — поток покажет панель после загрузки
}

func trayPanelHide() { tpPost(wmAppHide) }

// trayPanelClose — выход приложения: разрушить окно и WebView2 на их
// потоке и дождаться завершения не дольше timeout.
func trayPanelClose(timeout time.Duration) {
	if tpHwnd.Load() == 0 {
		return
	}
	tpPost(wmAppClose)
	select {
	case <-tpClosed:
	case <-time.After(timeout):
		appLogf("traypanel: поток панели не завершился за %v", timeout)
	}
}

// tpFallback — панель недоступна: открываем дашборд в браузере, как
// если бы пользователь кликнул пункт меню.
func tpFallback() {
	if url := tpDashURLGet(); url != "" {
		openBrowser(url)
	}
}

// ── поток окна: регистрация, создание, инициализация WebView2, цикл ─────

func trayPanelThread() {
	defer close(tpClosed)
	// падение этого горутины уронило бы всё приложение: любая ошибка
	// инициализации — это tpFailed и fallback в браузер, не краш
	defer func() {
		if r := recover(); r != nil {
			appLogf("traypanel: PANIC: %v\n%s", r, debug.Stack())
			tpFailed.Store(true)
			tpNavDone.Store(false)
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer tpHwnd.Store(0)

	// Per-Monitor V2 для окон этого потока: физические пиксели, чёткий
	// текст при любом масштабе (как у плашки обновления)
	if r, _, _ := procSetThreadDpi.Call(dpiCtxPerMonV2); r == 0 {
		appLogf("traypanel: SetThreadDpiAwarenessContext не сработал — панель будет размыта при масштабе ≠ 100%%")
	}
	// COM обязателен на потоке, создающем среду WebView2 (без него создание
	// падает синхронно с CO_E_NOTINITIALIZED, и колбэк приходит с env=nil)
	if r, _, _ := procCoInit.Call(0, 0x2 /*COINIT_APARTMENTTHREADED*/); int32(r) < 0 {
		appLogf("traypanel: CoInitializeEx: %08x", uint32(r))
	} else {
		defer procCoUninit.Call()
	}

	hinst, _, _ := procGetModuleH.Call(0)
	wcname, err := windows.UTF16PtrFromString(tpClassName)
	if err != nil {
		return
	}
	bg, _, _ := procCreateSolidBr.Call(tpBgRGB)
	var cls popClassEx
	cls.CbSize = uint32(unsafe.Sizeof(cls))
	cls.LpfnWndProc = syscall.NewCallback(trayPanelWndProc)
	cls.HInstance = hinst
	cls.HbrBackground = bg // тёмный фон до первой отрисовки WebView2
	cls.LpszClassName = uintptr(unsafe.Pointer(wcname))
	if r, _, _ := procRegClassExW.Call(uintptr(unsafe.Pointer(&cls))); r == 0 {
		appLogf("traypanel: RegisterClassEx не удался")
		tpFailed.Store(true)
		return
	}
	// WS_POPUP + TOPMOST|TOOLWINDOW (без NOACTIVATE: нужно ловить
	// деактивацию, чтобы закрываться по клику мимо)
	hwnd, _, _ := procCreateWindowEx.Call(
		uintptr(0x00000008|0x00000080),
		uintptr(unsafe.Pointer(wcname)), 0,
		uintptr(0x80000000), // WS_POPUP
		0, 0, uintptr(tpW), uintptr(tpH),
		0, 0, hinst, 0)
	if hwnd == 0 {
		appLogf("traypanel: CreateWindowEx не удался")
		tpFailed.Store(true)
		return
	}
	tpHwnd.Store(hwnd)

	pref := uint32(dwmcpRound)
	procDwmSetAttr.Call(hwnd, dwmwaRoundCorner, uintptr(unsafe.Pointer(&pref)), 4)
	// рамку рисует DWM (Windows 11) — ровно по скруглению окна; в CSS
	// рамки нет, иначе получались бы два несовпадающих скругления
	border := uint32(tpBorderRGB)
	procDwmSetAttr.Call(hwnd, dwmwaBorder, uintptr(unsafe.Pointer(&border)), 4)

	tpInitWebView(hwnd)

	var m popMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// tpInitWebView — среда+контроллер на текущем (оконном) потоке. Embed сам
// качает сообщения до готовности, дальше их качает наш цикл. Runtime нет —
// помечаем failed: левый клик откроет дашборд в браузере.
//
// Ограничение библиотеки: при сбое создания среды/контроллера go-webview2
// вызывает log.Fatalf (выход процесса) — перехватить это нельзя; проверка
// установленного Runtime ниже отсекает самый частый случай.
func tpInitWebView(hwnd uintptr) {
	fail := func(why string) {
		appLogf("traypanel: %s — левый клик откроет дашборд в браузере", why)
		tpFailed.Store(true)
		if tpWantShow.Swap(0) != 0 {
			tpFallback() // пользователь уже кликнул — не оставлять без ответа
		}
	}
	if ver, err := webviewloader.GetInstalledVersion(); err != nil || ver == "" {
		fail(fmt.Sprintf("WebView2 Runtime не найден (ver=%q err=%v)", ver, err))
		return
	}
	url := tpDashURLGet()
	if url == "" {
		fail("локальный сервер не запущен") // страница панели живёт на нём
		return
	}

	c := edge.NewChromium()
	c.DataPath = filepath.Join(os.Getenv("LOCALAPPDATA"), "SpeedTestTray", "WebView2")
	c.MessageCallback = tpOnMessage
	c.NavigationCompletedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2NavigationCompletedEventArgs) {
		tpNavDone.Store(true)
		procPostMessageW.Call(hwnd, wmAppShow, 0, 0) // если клик уже был
	}
	if !c.Embed(hwnd) {
		fail("Embed не удался")
		return
	}
	if ctrl := c.GetController(); ctrl != nil {
		if c2 := ctrl.GetICoreWebView2Controller2(); c2 != nil {
			// без этого первый кадр WebView2 — белая вспышка в тёмной панели
			_ = c2.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{A: 255, R: 0x19, G: 0x1B, B: 0x1F})
		}
	}
	if s, err := c.GetSettings(); err == nil {
		_ = s.PutAreDefaultContextMenusEnabled(false)
		_ = s.PutAreDevToolsEnabled(false)
		_ = s.PutIsZoomControlEnabled(false)
		_ = s.PutIsPinchZoomEnabled(false)
		_ = s.PutIsSwipeNavigationEnabled(false)
		_ = s.PutAreBrowserAcceleratorKeysEnabled(false)
		_ = s.PutIsStatusBarEnabled(false)
	}
	c.Init("document.addEventListener('contextmenu',function(e){e.preventDefault()});")
	tpChromium.Store(c)
	c.Resize() // границы = клиентская область в физических пикселях
	c.Navigate(strings.TrimRight(url, "/") + "/tray")
}

// ── сообщения из страницы (клики) ───────────────────────────────────────

// tpOnMessage — chrome.webview.postMessage из tray.html (поток панели).
// Действия с конфигом/меню/файлами уходят в горутину: поток панели не
// должен ждать запись config.json или ответ потока systray.
func tpOnMessage(raw string) {
	defer func() {
		if r := recover(); r != nil {
			appLogf("traypanel: PANIC в обработчике сообщения: %v\n%s", r, debug.Stack())
		}
	}()
	m, err := tpParseMsg(raw)
	if err != nil {
		appLogf("traypanel: %v", err)
		return
	}
	switch m.Act {
	case "hide":
		tpDoHide(tpHwnd.Load())
	case "exit":
		tpDoHide(tpHwnd.Load())
		if q := tpActions().onQuit; q != nil {
			go q()
		}
	default:
		go func() {
			defer func() {
				if r := recover(); r != nil {
					appLogf("traypanel: PANIC в действии %q: %v\n%s", m.Act, r, debug.Stack())
				}
			}()
			if !trayPanelDispatch(m) {
				appLogf("traypanel: отклонено действие %q (v=%v s=%q)", m.Act, m.V, m.S)
			}
			trayPanelRepaint()
		}()
	}
}

// ── пуш состояния в страницу ────────────────────────────────────────────

// tpPushState — Eval на потоке панели: window.__tpState(JSON). JSON не
// содержит сырых NUL (Eval библиотеки на них падает) — encoding/json
// экранирует управляющие символы.
func tpPushState() {
	c := tpChromium.Load()
	if c == nil || !tpNavDone.Load() {
		return
	}
	c.Eval("window.__tpState&&window.__tpState(" + string(trayPanelStateJSON()) + ");")
}

// ── показ / скрытие (только поток панели) ───────────────────────────────

// tpMonitorDPI — эффективный DPI монитора (Per-Monitor V2).
func tpMonitorDPI(hmon uintptr) int32 {
	var dx, dy uint32
	if hr, _, _ := procGetDpiForMon.Call(hmon, 0, /*MDT_EFFECTIVE_DPI*/
		uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); int32(hr) >= 0 && dx > 0 {
		return int32(dx)
	}
	return 96
}

// tpTaskbar — прямоугольник и сторона панели задач (для автоскрытия).
func tpTaskbar() (tpRect, int, bool) {
	var abd struct {
		CbSize  uint32
		_       uint32
		HWnd    uintptr
		CallMsg uint32
		UEdge   uint32
		Rc      tpRect
		LParam  uintptr
	}
	abd.CbSize = uint32(unsafe.Sizeof(abd))
	r, _, _ := procSHAppBarMsg.Call(5 /*ABM_GETTASKBARPOS*/, uintptr(unsafe.Pointer(&abd)))
	if r == 0 {
		return tpRect{}, edgeBottom, false
	}
	return abd.Rc, int(abd.UEdge), true
}

// tpPlaceAt — позиция и размер панели у точки (x, y): монитор под
// курсором, его DPI, рабочая область и сторона панели задач.
func tpPlaceAt(x, y int32) (px, py, pw, ph int32) {
	pt := uintptr(uint32(x)) | uintptr(uint32(y))<<32 // POINT по значению (x64)
	hmon, _, _ := procMonFromPoint.Call(pt, 2 /*MONITOR_DEFAULTTONEAREST*/)
	var mi struct {
		CbSize  uint32
		Monitor tpRect
		Work    tpRect
		Flags   uint32
	}
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	dpi := int32(96)
	if hmon == 0 {
		mi.Monitor = tpRect{0, 0, 1920, 1080}
		mi.Work = mi.Monitor
	} else {
		procGetMonInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
		dpi = tpMonitorDPI(hmon)
	}
	tb, tbEdge, tbOK := tpTaskbar()
	area, edge := tpAnchorArea(mi.Monitor, mi.Work, tb, tbEdge, tbOK)
	return tpPlaceRect(area, edge, tpPhys(tpW, dpi), tpPhys(tpH, dpi), tpPhys(tpMargin, dpi))
}

func tpCursor() (int32, int32) {
	var pt popPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y
}

// tpDoShow — показать панель у курсора (поток панели). Срабатывает, когда
// одновременно есть свежий клик и загруженная страница.
func tpDoShow(hwnd uintptr) {
	c := tpChromium.Load()
	if hwnd == 0 || c == nil || !tpNavDone.Load() {
		return // покажем по NavigationCompleted
	}
	at := tpWantShow.Swap(0)
	if at == 0 || time.Since(time.UnixMilli(at)) > tpWantTTL || tpVisible.Load() {
		return // клик устарел (долгий холодный старт) — не выскакивать внезапно
	}
	cx, cy := tpCursor() // курсор читаем на этом (DPI-aware) потоке
	tpCurX, tpCurY = cx, cy
	x, y, w, h := tpPlaceAt(cx, cy)
	_ = c.Show()
	tpVisible.Store(true)
	tpPushState() // свежие данные до появления окна
	procSetWindowPos.Call(hwnd, ^uintptr(0) /*HWND_TOPMOST*/, uintptr(x), uintptr(y),
		uintptr(w), uintptr(h), uintptr(swpShowWindow))
	c.Resize()
	_ = c.NotifyParentWindowPositionChanged()
	tpShownAt.Store(time.Now().UnixMilli())
	tpActivate(hwnd)
	c.Focus() // клавиатура (Escape) работает сразу
	procSetTimer.Call(hwnd, tpTimerPin, 2000)
	procSetTimer.Call(hwnd, tpTimerTick, 1000)
	procSetTimer.Call(hwnd, tpTimerWatch, 250)
}

// tpActivate — сделать панель активным окном: без этого клик мимо не
// придёт как WM_ACTIVATE(WA_INACTIVE). Если Windows отказала (фокус у
// другого процесса), пробуем через присоединение очереди ввода; не вышло —
// панель всё равно закроет сторож фокуса.
func tpActivate(hwnd uintptr) {
	procSetForegroundW.Call(hwnd)
	if fg, _, _ := procGetForegroundW.Call(); fg == hwnd {
		return
	}
	fg, _, _ := procGetForegroundW.Call()
	fgTid, _, _ := procGetWndThreadID.Call(fg, 0)
	myTid, _, _ := procGetCurrentTid.Call()
	if fgTid != 0 && fgTid != myTid {
		procAttachThread.Call(myTid, fgTid, 1)
		procBringToTop.Call(hwnd)
		procSetForegroundW.Call(hwnd)
		procAttachThread.Call(myTid, fgTid, 0)
	}
}

// tpDoHide — спрятать панель (поток панели).
func tpDoHide(hwnd uintptr) {
	if hwnd == 0 || !tpVisible.Swap(false) {
		return
	}
	procKillTimer.Call(hwnd, tpTimerPin)
	procKillTimer.Call(hwnd, tpTimerTick)
	procKillTimer.Call(hwnd, tpTimerWatch)
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0,
		uintptr(swpNoSize|swpNoMove|swpNoActivate|swpHideWindow))
	tpLastHide.Store(time.Now().UnixMilli())
	if c := tpChromium.Load(); c != nil {
		_ = c.Hide() // пауза рендера и таймеров страницы, пока окно спрятано
	}
}

// tpFocusLost — сторож: панель видима дольше 600 мс, а активное окно —
// чужое (SetForegroundWindow не сработал или фокус ушёл без WM_ACTIVATE).
func tpFocusLost(hwnd uintptr) bool {
	if time.Since(time.UnixMilli(tpShownAt.Load())) < 600*time.Millisecond {
		return false
	}
	fg, _, _ := procGetForegroundW.Call()
	if fg == 0 {
		return false // переключение окон в процессе — проверим на следующем тике
	}
	root, _, _ := procGetAncestor.Call(fg, gaRoot)
	return fg != hwnd && root != hwnd
}

func tpPower(f func()) {
	if f == nil {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				appLogf("traypanel: PANIC в обработчике питания: %v", r)
			}
		}()
		f()
	}()
}

// ── оконная процедура ───────────────────────────────────────────────────

func trayPanelWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) (ret uintptr) {
	// паника в колбэке Windows обходит recover потока — ловим здесь
	defer func() {
		if r := recover(); r != nil {
			appLogf("traypanel: PANIC в wndproc (msg=%#x): %v\n%s", msg, r, debug.Stack())
			ret = 0
		}
	}()
	switch msg {
	case wmActivate:
		if int32(int16(wParam)) == waInactive {
			tpDoHide(hwnd) // клик мимо панели — закрыть
		}
		return 0
	case wmSize:
		if c := tpChromium.Load(); c != nil {
			c.Resize()
		}
		return 0
	case wmPosChg:
		if c := tpChromium.Load(); c != nil {
			_ = c.NotifyParentWindowPositionChanged()
		}
		// WM_SIZE рассылает DefWindowProc из WM_WINDOWPOSCHANGED
	case wmDpiChg:
		// панель переехала на монитор с другим масштабом: пересчитать
		// размер и позицию у той же точки (предложенный системой rect
		// прижимал бы окно к старому углу)
		if tpVisible.Load() {
			x, y, w, h := tpPlaceAt(tpCurX, tpCurY)
			procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h),
				uintptr(swpNoZOrder|swpNoActivate))
		}
		return 0
	case wmPowerBcast:
		tpPowerMu.Lock()
		onS, onR := tpOnSuspend, tpOnResume
		tpPowerMu.Unlock()
		switch wParam {
		case pbtSuspend:
			tpDoHide(hwnd)
			tpPower(onS)
		case pbtResumeAut:
			tpPower(onR)
		}
		return 1 // TRUE
	case wmAppPush:
		if tpVisible.Load() {
			tpPushState()
		}
		return 0
	case wmAppShow:
		tpDoShow(hwnd)
		return 0
	case wmAppHide:
		tpDoHide(hwnd)
		return 0
	case wmAppClose:
		tpDoHide(hwnd)
		procDestroyWindow.Call(hwnd)
		return 0
	case wmTimer:
		switch int32(wParam) {
		case tpTimerPin:
			if tpVisible.Load() {
				procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0,
					uintptr(swpNoSize|swpNoMove|swpNoActivate))
			}
		case tpTimerTick:
			if tpVisible.Load() {
				tpPushState()
			}
		case tpTimerWatch:
			if tpVisible.Load() && tpFocusLost(hwnd) {
				tpDoHide(hwnd)
			}
		}
		return 0
	case wmDestroy:
		tpChromium.Store(nil)
		tpNavDone.Store(false)
		procPostQuitMsg.Call(0)
		return 0
	}
	rv, _, _ := procDefWndProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return rv
}
