//go:build windows

package main

// Оконная часть плашки обновления: маленькое POPUP-окно без панели задач и
// без перехвата фокуса (WS_EX_NOACTIVATE|TOPMOST|TOOLWINDOW), прижатое к
// трее. Отрисовка — GDI на WM_PAINT: тёмная карточка, зелёная полоса
// прогресса, две строки текста. Клик обрабатывает updPopClick().
// Окно живёт в отдельном потоке с циклом сообщений; Show/Hide/Invalidate
// безопасно звать из чужих потоков.

import (
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32 = windows.NewLazySystemDLL("user32.dll")
	modGdi32  = windows.NewLazySystemDLL("gdi32.dll")
	modDwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procGetModuleH     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	procSetTimer       = modUser32.NewProc("SetTimer")
	procFindWindowW    = modUser32.NewProc("FindWindowW")
	procGetWindowRect  = modUser32.NewProc("GetWindowRect")
	procSysParamsInfoW = modUser32.NewProc("SystemParametersInfoW")
	procRegClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowEx = modUser32.NewProc("CreateWindowExW")
	procDefWndProc     = modUser32.NewProc("DefWindowProcW")
	procGetMessageW    = modUser32.NewProc("GetMessageW")
	procTranslateMsg   = modUser32.NewProc("TranslateMessage")
	procDispatchMsg    = modUser32.NewProc("DispatchMessageW")
	procShowWindow     = modUser32.NewProc("ShowWindow")
	procSetWindowPos   = modUser32.NewProc("SetWindowPos")
	procInvalidateRect = modUser32.NewProc("InvalidateRect")
	procGetClientRect  = modUser32.NewProc("GetClientRect")
	procBeginPaint     = modUser32.NewProc("BeginPaint")
	procEndPaint       = modUser32.NewProc("EndPaint")
	procFillRect       = modUser32.NewProc("FillRect")
	procFrameRect      = modUser32.NewProc("FrameRect")
	procDrawTextW      = modUser32.NewProc("DrawTextW")
	procSetBkMode      = modGdi32.NewProc("SetBkMode")
	procSetTextColor   = modGdi32.NewProc("SetTextColor")
	procSelectObject   = modGdi32.NewProc("SelectObject")
	procDeleteObject   = modGdi32.NewProc("DeleteObject")
	procCreateSolidBr  = modGdi32.NewProc("CreateSolidBrush")
	procCreateFontW    = modGdi32.NewProc("CreateFontW")
	procGetDpiForWin   = modUser32.NewProc("GetDpiForWindow")
	procSetThreadDpi   = modUser32.NewProc("SetThreadDpiAwarenessContext")
	procLoadCursorW    = modUser32.NewProc("LoadCursorW")
	procSetCursor      = modUser32.NewProc("SetCursor")
	procDwmSetAttr     = modDwmapi.NewProc("DwmSetWindowAttribute")
)

// ── минимальные зеркала структур Win32 (x64) ─────────────────────────────

type popRect struct{ Left, Top, Right, Bottom int32 }

type popPoint struct{ X, Y int32 }

type popMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      popPoint
}

type popPaint struct {
	HDC      uintptr
	FErase   int32
	RcPaint  popRect // @12: у PAINTSTRUCT нет паддинга после fErase (RECT align 4)
	FRestore int32
	FIncUpd  int32
	Reserved [32]byte
}

type popClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  uintptr
	LpszClassName uintptr
	HIconSm       uintptr
}

const (
	popClassName     = "SpeedTestTrayUpdPop"
	popW, popH       = 280, 92 // логические пиксели при 96 DPI
	popWmAppQuit     = 0x0400 + 1
	dpiCtxPerMonV2   = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSetCursor      = 0x0020
	wmLButtonUp      = 0x0202
	wmDestroy        = 0x0002
	swHide           = 0
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoActivate    = 0x0010
	swpShowWindow    = 0x0040
	swpHideWindow    = 0x0080
	dtSingleLine     = 0x0020
	dtCenter         = 0x0001
	dtVCenter        = 0x0004
	dtEndEllipsis    = 0x8000
	dtNoPrefix       = 0x0800
	dwmwaRoundCorner = 33
	dwmcpRound       = 2
	idcHand          = 32649
	htClient         = 1
)

// цвета (COLORREF: 0x00BBGGRR)
const (
	popColBg     = 0x001E1A18 // фон карточки RGB(24,26,30)
	popColBorder = 0x004C4440 // рамка RGB(64,68,76)
	popColText   = 0x00ECEAE8 // основной текст RGB(232,234,236)
	popColMuted  = 0x00A09894 // второстепенный RGB(148,152,160)
	popColErr    = 0x007171F8 // ошибка RGB(248,113,113)
	popColTrack  = 0x00342E2A // дорожка полосы RGB(42,46,52)
	popColBar    = 0x005EC522 // полоса прогресса RGB(34,197,94) — как в дашборде
)

var (
	updPopHwnd    atomic.Uintptr
	updPopOnce    sync.Once
	popFontBig    uintptr
	popFontSmall  uintptr
	popFontDpi    int32
	updPopHandCur uintptr
)

// ── публичные точки входа (зовёт updpop.go, можно из чужого потока) ─────

func updPopWinShow() { updPopWinPlace(true) }
func updPopWinHide() { updPopWinPlace(false) }
func updPopWinRepaint() {
	if hwnd := updPopHwnd.Load(); hwnd != 0 {
		procInvalidateRect.Call(hwnd, 0, 0)
	}
}

// updPopWinPlace создаёт (лениво) окно в своём потоке и показывает/прячет
// его у трея.
func updPopWinPlace(show bool) {
	updPopOnce.Do(func() { go updPopWinThread() })
	hwnd := updPopWaitHwnd()
	if hwnd == 0 {
		return
	}
	x, y := updPopAnchor(hwnd)
	flags := uintptr(swpNoSize | swpNoActivate)
	if show {
		flags |= swpShowWindow
	} else {
		flags |= swpHideWindow
	}
	procSetWindowPos.Call(hwnd, ^uintptr(0), /*HWND_TOPMOST*/
		uintptr(x), uintptr(y), 0, 0, flags)
	procInvalidateRect.Call(hwnd, 0, 0)
}

// updPopWaitHwnd ждёт, пока поток окна создаст окно (до ~2 с).
func updPopWaitHwnd() uintptr {
	for i := 0; i < 200; i++ {
		if h := updPopHwnd.Load(); h != 0 {
			return h
		}
		time.Sleep(10 * time.Millisecond)
	}
	return 0
}

// updPopWinThread — поток окна: регистрация, создание, цикл сообщений.
func updPopWinThread() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procSetThreadDpi.Call(dpiCtxPerMonV2) // физические пиксели, чёткий текст

	hinst, _, _ := procGetModuleH.Call(0)
	wcname, err := windows.UTF16PtrFromString(popClassName)
	if err != nil {
		return
	}
	var cls popClassEx
	cls.CbSize = uint32(unsafe.Sizeof(cls))
	cls.LpfnWndProc = syscall.NewCallback(updPopWndProc)
	cls.HInstance = hinst
	cls.LpszClassName = uintptr(unsafe.Pointer(wcname))
	if r, _, _ := procRegClassExW.Call(uintptr(unsafe.Pointer(&cls))); r == 0 {
		return
	}

	// создание скрытым: покажет updPopWinPlace своим SWP_SHOWWINDOW
	hwnd, _, _ := procCreateWindowEx.Call(
		uintptr(0x00000008|0x00000080|0x08000000), // TOPMOST|TOOLWINDOW|NOACTIVATE
		uintptr(unsafe.Pointer(wcname)), 0,
		uintptr(0x80000000), // WS_POPUP
		100, 100, uintptr(popW), uintptr(popH),
		0, 0, hinst, 0)
	if hwnd == 0 {
		return
	}
	updPopHwnd.Store(hwnd)

	// Пере-закрепление topmost: полноэкранные прозрачные оверлеи (Telegram
	// и т.п.) тоже живут в topmost-полосе и встают выше — раз в 2 с
	// возвращаем себе верхнюю позицию, пока плашка видима.
	procSetTimer.Call(hwnd, 1, 2000)

	// скруглённые углы (Win11; на Win10 просто не сработает)
	pref := uint32(dwmcpRound)
	procDwmSetAttr.Call(hwnd, dwmwaRoundCorner, uintptr(unsafe.Pointer(&pref)), 4)

	var m popMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1: // ошибка
			return
		case 0: // WM_QUIT
			return
		}
		procTranslateMsg.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// updPopWndProc — единственная оконная процедура плашки.
func updPopWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmPaint:
		var ps popPaint
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			updPopPaintClient(hwnd, hdc)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0
	case wmEraseBkgnd:
		return 1 // фон красим сами — без мерцания
	case wmLButtonUp:
		updPopClick()
		return 0
	case wmSetCursor: // рука на клиенте — плашка кликабельна
		if int32(int16(lParam)) == htClient { // LOWORD = hit-test
			if updPopHandCur == 0 {
				cur, _, _ := procLoadCursorW.Call(0, uintptr(idcHand))
				updPopHandCur = cur
			}
			procSetCursor.Call(updPopHandCur)
			return 1
		}
	case 0x0113: // WM_TIMER: вернуть себе верх topmost-полосы (позицию не трогаем!)
		procSetWindowPos.Call(hwnd, ^uintptr(0) /*HWND_TOPMOST*/, 0, 0, 0, 0,
			uintptr(swpNoSize|swpNoMove|swpNoActivate))
	}
	rv, _, _ := procDefWndProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return rv
}

// updPopSize — размеры окна в физических пикселях по DPI монитора.
func updPopSize(dpi int32) (int32, int32) {
	s := dpi / 96
	if s < 1 {
		s = 1
	}
	return popW * s, popH * s
}

// updPopAnchor — точка над треем (или правым нижним углом рабочей области).
func updPopAnchor(hwnd uintptr) (int32, int32) {
	dpi, _, _ := procGetDpiForWin.Call(hwnd)
	w, h := updPopSize(int32(dpi))
	const margin = 12

	var tr popRect
	tray, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(mustUTF16("Shell_TrayWnd"))), 0)
	if tray != 0 {
		r, _, _ := procGetWindowRect.Call(tray, uintptr(unsafe.Pointer(&tr)))
		if r != 0 && tr.Right-tr.Left > 100 {
			if tr.Bottom-tr.Top <= tr.Right-tr.Left { // горизонтальная панель
				return tr.Right - w - margin, tr.Top - h - margin
			}
			return tr.Left - w - margin, tr.Bottom - h - margin // вертикальная
		}
	}
	var wa popRect
	r, _, _ := procSysParamsInfoW.Call(0x0030 /*SPI_GETWORKAREA*/, 0,
		uintptr(unsafe.Pointer(&wa)), 0)
	if r != 0 {
		return wa.Right - w - margin, wa.Bottom - h - margin
	}
	return 100, 100
}

func mustUTF16(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// ── отрисовка ──────────────────────────────────────────────────────────

func popBrush(color uint32) uintptr {
	h, _, _ := procCreateSolidBr.Call(uintptr(color))
	return h
}

func popFont(dpi int32, key int, height, weight int32) uintptr {
	// key: 0 — большой, 1 — мелкий (кэш двух шрифтов на текущий DPI)
	if popFontDpi == dpi {
		if key == 0 && popFontBig != 0 {
			return popFontBig
		}
		if key == 1 && popFontSmall != 0 {
			return popFontSmall
		}
	}
	h, _, _ := procCreateFontW.Call(
		uintptr(-height), 0, 0, 0, uintptr(weight), // высота, ширина, наклон, ориентация, жирность
		0, 0, 0, // курсив, подчёркивание, зачёркивание
		0, 0, 0, 5 /*CLEARTYPE_QUALITY*/, 0, // набор, точность, клип, качество, семейство
		uintptr(unsafe.Pointer(mustUTF16("Segoe UI"))))
	if key == 0 {
		if popFontBig != 0 {
			procDeleteObject.Call(popFontBig)
		}
		popFontBig = h
	} else {
		if popFontSmall != 0 {
			procDeleteObject.Call(popFontSmall)
		}
		popFontSmall = h
	}
	popFontDpi = dpi
	return h
}

// updPopPaintClient рисует карточку: фон, рамка, заголовок, полоса, подпись.
func updPopPaintClient(hwnd, hdc uintptr) {
	var rc popRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	dpi, _, _ := procGetDpiForWin.Call(hwnd)
	ds := int32(dpi) / 96
	if ds < 1 {
		ds = 1
	}

	bg := popBrush(popColBg)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), bg)
	procDeleteObject.Call(bg)
	border := popBrush(popColBorder)
	// FrameRect рисует по переданному прямоугольнику — ужимаем на пиксель
	line := popRect{Left: rc.Left, Top: rc.Top, Right: rc.Right - 1, Bottom: rc.Bottom - 1}
	procFrameRect.Call(hdc, uintptr(unsafe.Pointer(&line)), border)
	procDeleteObject.Call(border)

	procSetBkMode.Call(hdc, 1 /*TRANSPARENT*/)
	state := updPopState()

	pad := int32(14 * ds)
	fontBig := popFont(int32(dpi), 0, 16, 600)
	fontSmall := popFont(int32(dpi), 1, 12, 400)

	// заголовок
	titleColor := uint32(popColText)
	if state == updError {
		titleColor = popColErr
	}
	procSetTextColor.Call(hdc, uintptr(titleColor))
	procSelectObject.Call(hdc, fontBig)
	drawPopLine(hdc, pad, pad, w-2*pad, 22*ds, updPopTitle(), dtNoPrefix)

	// полоса прогресса — только пока качается
	if state == updDownloading {
		barY := pad + 28*ds
		track := popRect{Left: pad, Top: barY, Right: w - pad, Bottom: barY + 6*ds}
		tbr := popBrush(popColTrack)
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&track)), tbr)
		procDeleteObject.Call(tbr)
		frac := updPopFrac()
		if frac > 0 {
			fw := int32(float64(track.Right-track.Left) * frac)
			if fw < 2*ds {
				fw = 2 * ds
			}
			fill := popRect{Left: track.Left, Top: track.Top, Right: track.Left + fw, Bottom: track.Bottom}
			fbr := popBrush(popColBar)
			procFillRect.Call(hdc, uintptr(unsafe.Pointer(&fill)), fbr)
			procDeleteObject.Call(fbr)
		}
	}

	// подпись
	subColor := uint32(popColMuted)
	procSetTextColor.Call(hdc, uintptr(subColor))
	procSelectObject.Call(hdc, fontSmall)
	subY := int32(h) - pad - 16*ds
	drawPopLine(hdc, pad, subY, w-2*pad, 16*ds, updPopSub(),
		dtEndEllipsis|dtNoPrefix)
}

// drawPopLine — одна строка DrawTextW в заданной полосе.
func drawPopLine(hdc uintptr, x, y, w, h int32, text string, flags uintptr) {
	if text == "" {
		return
	}
	rc := popRect{Left: x, Top: y, Right: x + w, Bottom: y + h}
	procDrawTextW.Call(hdc,
		uintptr(unsafe.Pointer(mustUTF16(text))),
		uintptr(len([]rune(text))), // cchText
		uintptr(unsafe.Pointer(&rc)),
		uintptr(dtSingleLine|dtCenter|dtVCenter)|flags)
}

// ── снимок состояния под замком (для отрисовки) ────────────────────────

func updPopState() string {
	updPopMu.Lock()
	defer updPopMu.Unlock()
	return updPopCur.State
}

func updPopFrac() float64 {
	updPopMu.Lock()
	defer updPopMu.Unlock()
	s := updPopCur
	if s.Total <= 0 {
		return 0
	}
	f := float64(s.Recv) / float64(s.Total)
	if f > 1 {
		f = 1
	}
	return f
}
