//go:build windows

package main

// Добыча данных Wi-Fi через готовые биндинги wlanapi
// (github.com/deploymenttheory/go-bindings-win32, пакет bindings/win32/
// networkmanagement/wifi): WlanScan обновляет список сетей адаптера,
// WlanGetNetworkBssList отдаёт точки с точными dBm и центральной частотой —
// без локалей и кодировок, в отличие от текста netsh (он остаётся запасным
// источником). На Win11 без служб определения местоположения wlanapi
// отвечает ERROR_ACCESS_DENIED — это превращается в blocked="location"
// для честной подсказки на карточке.

// netshDecode перекодирует вывод netsh в UTF-8: консольные утилиты пишут
// в OEM-кодировке (cp866 на русской Windows), при чтении из пайпа
// получается не-UTF-8 байтовый поток. Чистый ASCII/UTF-8 не трогаем.

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	rtw "github.com/deploymenttheory/go-bindings-win32/bindings/runtime/win32"
	fdn "github.com/deploymenttheory/go-bindings-win32/bindings/win32/foundation"
	wifib "github.com/deploymenttheory/go-bindings-win32/bindings/win32/networkmanagement/wifi"
)

// rtGUID — GUID из биндингов (поля интерфейсов и вызовов wlanapi).
type rtGUID = rtw.GUID

var modKernel32 = syscall.NewLazyDLL("kernel32.dll")
var procMultiByteToWideChar = modKernel32.NewProc("MultiByteToWideChar")

const wlanMaxIfaces = 16 // защита от мусора в числе интерфейсов

// wsWlanErr — ошибка вызова wlanapi с кодом (5 = ERROR_ACCESS_DENIED).
func wsWlanErr(fn string, code uint32) error {
	return fmt.Errorf("wlanapi %s: error %d", fn, code)
}

// wifiTriggerScan просит адаптеры обновить список видимых сетей; скан
// идёт пару секунд асинхронно, дальше читается BSS-список (или кеш).
func wifiTriggerScan() {
	var neg uint32
	var h fdn.HANDLE
	if r := wifib.WlanOpenHandle(2, &neg, &h); r != 0 {
		return
	}
	defer wifib.WlanCloseHandle(h)

	var list *wifib.WLAN_INTERFACE_INFO_LIST
	if r := wifib.WlanEnumInterfaces(h, &list); r != 0 || list == nil {
		return
	}
	defer wifib.WlanFreeMemory(unsafe.Pointer(list))

	n := int(list.DwNumberOfItems)
	if n <= 0 || n > wlanMaxIfaces {
		return
	}
	entries := unsafe.Slice(&list.InterfaceInfo[0], n)
	for i := range entries {
		wifib.WlanScan(h, &entries[i].InterfaceGuid, nil, nil)
	}
}

// wifiAcquireNative — основной путь: BSS-список всех адаптеров + текущее
// подключение. errWifiAccessDenied = «включите службы местоположения».
func wifiAcquireNative() ([]wifiBss, *wifiCur, error) {
	var neg uint32
	var h fdn.HANDLE
	if r := wifib.WlanOpenHandle(2, &neg, &h); r != 0 {
		return nil, nil, wsWlanErr("WlanOpenHandle", r)
	}
	defer wifib.WlanCloseHandle(h)

	var list *wifib.WLAN_INTERFACE_INFO_LIST
	if r := wifib.WlanEnumInterfaces(h, &list); r != 0 || list == nil {
		return nil, nil, wsWlanErr("WlanEnumInterfaces", r)
	}
	defer wifib.WlanFreeMemory(unsafe.Pointer(list))

	n := int(list.DwNumberOfItems)
	if n <= 0 {
		return nil, nil, errors.New("wlanapi: no wifi interfaces")
	}
	if n > wlanMaxIfaces {
		n = wlanMaxIfaces
	}
	entries := unsafe.Slice(&list.InterfaceInfo[0], n)

	var nets []wifiBss
	var cur *wifiCur
	var curBSSID string
	for i := range entries {
		guid := &entries[i].InterfaceGuid
		if c, bssid := wifiQueryConnection(h, guid); cur == nil && c != nil {
			cur, curBSSID = c, bssid
		}
		ns, err := wifiBssList(h, guid)
		if err != nil {
			return nil, nil, err
		}
		nets = append(nets, ns...)
	}
	// канал/полосу текущего подключения берём из BSS-списка по BSSID
	if cur != nil && curBSSID != "" {
		for _, nt := range nets {
			if nt.BSSID == curBSSID {
				cur.Channel, cur.Band = nt.Channel, nt.Band
			}
		}
	}
	return nets, cur, nil
}

// wifiBssList — видимые точки одного адаптера.
func wifiBssList(h fdn.HANDLE, guid *rtGUID) ([]wifiBss, error) {
	var bl *wifib.WLAN_BSS_LIST
	// dot11_BSS_type_any = 3: все типы сетей; pDot11Ssid = nil: все SSID
	if r := wifib.WlanGetNetworkBssList(h, guid, nil, wifib.DOT11_BSS_TYPE(3), false, &bl); r != 0 {
		return nil, wsWlanErr("WlanGetNetworkBssList", r)
	}
	defer wifib.WlanFreeMemory(unsafe.Pointer(bl))

	m := int(bl.DwNumberOfItems)
	if m <= 0 {
		return nil, nil
	}
	entries := unsafe.Slice(&bl.WlanBssEntries[0], m)
	out := make([]wifiBss, 0, m)
	for _, e := range entries {
		band, ch := wifiFreqToCh(e.UlChCenterFrequency)
		if ch == 0 {
			continue // неизвестная частота — в карту не попадёт
		}
		out = append(out, wifiBss{
			SSID: string(e.Dot11Ssid.UcSSID[:e.Dot11Ssid.USSIDLength]),
			BSSID: fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
				e.Dot11Bssid[0], e.Dot11Bssid[1], e.Dot11Bssid[2],
				e.Dot11Bssid[3], e.Dot11Bssid[4], e.Dot11Bssid[5]),
			Channel:   ch,
			SignalPct: wifiDbmToPct(e.LRssi),
			Band:      band,
		})
	}
	return out, nil
}

// wifiQueryConnection — текущее подключение адаптера (состояние 1 =
// «connected»); канал заполняется позже из BSS-списка по BSSID.
func wifiQueryConnection(h fdn.HANDLE, guid *rtGUID) (*wifiCur, string) {
	var size uint32
	var p unsafe.Pointer
	var ot wifib.WLAN_OPCODE_VALUE_TYPE
	if r := wifib.WlanQueryInterface(h, guid,
		wifib.Wlan_intf_opcode_current_connection, &size, &p, &ot); r != 0 || p == nil {
		return nil, ""
	}
	defer wifib.WlanFreeMemory(p)

	attr := (*wifib.WLAN_CONNECTION_ATTRIBUTES)(p)
	if attr.IsState != wifib.Wlan_interface_state_connected {
		return nil, ""
	}
	ssid := attr.WlanAssociationAttributes.Dot11Ssid
	b := attr.WlanAssociationAttributes.Dot11Bssid
	bssid := fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		b[0], b[1], b[2], b[3], b[4], b[5])
	return &wifiCur{
		Connected: true,
		SSID:      string(ssid.UcSSID[:ssid.USSIDLength]),
		SignalPct: int(attr.WlanAssociationAttributes.WlanSignalQuality),
	}, bssid
}

// netshDecode — не-UTF-8 байты декодируем как cp866 через
// MultiByteToWideChar (866 → 1200); неудача — вернём как есть.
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
