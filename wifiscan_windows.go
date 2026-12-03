//go:build windows

package main

// wifiTriggerScan просит адаптеры Wi-Fi обновить список видимых сетей
// (WlanScan из wlanapi.dll — тот же приём прямых syscall, что GetBestRoute
// и IcmpSendEcho). Скан идёт пару секунд асинхронно; данные дальше снимает
// netsh из уже обновлённого кеша WLAN AutoConfig. Любая неудача — «ок»:
// netsh просто покажет чуть менее свежий список.

// netshDecode перекодирует вывод netsh в UTF-8: консольные утилиты пишут
// в OEM-кодировке (cp866 на русской Windows), при чтении из пайпа
// получается не-UTF-8 байтовый поток. Чистый ASCII/UTF-8 не трогаем.

import (
	"os/exec"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

var (
	modWlan               = syscall.NewLazyDLL("wlanapi.dll")
	procWlanOpenHandle    = modWlan.NewProc("WlanOpenHandle")
	procWlanCloseHandle   = modWlan.NewProc("WlanCloseHandle")
	procWlanEnumInterface = modWlan.NewProc("WlanEnumInterfaces")
	procWlanFreeMemory    = modWlan.NewProc("WlanFreeMemory")
	procWlanScan          = modWlan.NewProc("WlanScan")

	modKernel32             = syscall.NewLazyDLL("kernel32.dll")
	procMultiByteToWideChar = modKernel32.NewProc("MultiByteToWideChar")
)

// wlanIfaceInfoSize — sizeof(WLAN_INTERFACE_INFO):
// GUID (16) + описание [256]uint16 (512) + состояние (4).
const wlanIfaceInfoSize = 16 + 256*2 + 4

// wlanIfaceListHdr — заголовок WLAN_INTERFACE_INFO_LIST; дальше массив
// структур переменной длины, поэтому обходим записи по смещениям.
type wlanIfaceListHdr struct {
	nItems uint32
	index  uint32
}

const wlanMaxIfaces = 16 // защита от мусора в nItems

func wifiTriggerScan() {
	// ВАЖНО: HANDLE в WinAPI — машинное слово (8 байт на x64). uint32 здесь
	// Windows перезаписал бы соседние переменные стека → порча стека и
	// падение процесса при первом скане. Так же, как handle в ping_windows.go.
	var h uintptr
	var negotiated uint32
	r1, _, _ := procWlanOpenHandle.Call(2, 0, // 2 = WLAN_API_VERSION_2_0
		uintptr(unsafe.Pointer(&negotiated)), uintptr(unsafe.Pointer(&h)))
	if r1 != 0 {
		return
	}
	defer procWlanCloseHandle.Call(h, 0)

	var list *wlanIfaceListHdr
	r1, _, _ = procWlanEnumInterface.Call(h, 0, uintptr(unsafe.Pointer(&list)))
	if r1 != 0 || list == nil {
		return
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(list)))

	n := int(list.nItems)
	if n <= 0 || n > wlanMaxIfaces {
		return
	}
	first := uintptr(unsafe.Pointer(list)) + unsafe.Sizeof(*list)
	for i := 0; i < n; i++ {
		_, _, _ = procWlanScan.Call(h, first+uintptr(i)*wlanIfaceInfoSize, 0, 0, 0)
	}
}

// netshDecode — не-UTF-8 байты декодируем как cp866 через
// MultiByteToWideChar (256 → 1200); неудача — вернём как есть.
func netshDecode(b []byte) string {
	if len(b) == 0 || utf8.Valid(b) {
		return string(b)
	}
	const cpOem866, cpUTF16 = 866, 1200
	src := uintptr(unsafe.Pointer(&b[0]))
	n, _, _ := procMultiByteToWideChar.Call(cpOem866, 0, src, uintptr(len(b)), 0, 0)
	if n == 0 {
		return string(b)
	}
	dst := make([]uint16, n)
	r1, _, _ := procMultiByteToWideChar.Call(cpOem866, 0, src, uintptr(len(b)),
		uintptr(unsafe.Pointer(&dst[0])), uintptr(len(dst)))
	if r1 == 0 {
		return string(b)
	}
	return string(utf16.Decode(dst[:r1]))
}

// wifiOpenLocationSettings — настройки «Расположение», куда ведёт
// подсказка на карточке Wi-Fi (Windows прячет Wi-Fi-данные без них).
func wifiOpenLocationSettings() {
	cmd := exec.Command("cmd", "/c", "start", "", "ms-settings:privacy-location")
	cmd.SysProcAttr = hideConsoleSysProcAttr()
	_ = cmd.Start()
}
