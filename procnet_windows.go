//go:build windows

package main

// Платформенная часть «кто потребляет интернет»:
//  - servicesByPid: службы Windows по PID (готовые биндинги advapi32 из
//    deploymenttheory) — чтобы svchost.exe перестал быть безымянным;
//  - dnsCacheIPNames: ip → домен из кэша DNS Windows (dnsapi:
//    DnsGetCacheDataTable + DnsQuery только из кэша, без выхода в сеть) —
//    reverse-DNS у большинства CDN отсутствует, а домен, по которому
//    приложение реально обращалось, лежит в локальном кэше;
//  - openDataUsage: страница «Использование данных» в настройках Windows —
//    точный расход по приложениям за 30 дней (включая UDP) считает сама
//    система; без прав администратора нашему процессу туда не добраться.

import (
	"net"
	"os/exec"
	"unsafe"

	svc "github.com/deploymenttheory/go-bindings-win32/bindings/win32/system/services"
	"golang.org/x/sys/windows"
)

// ── службы: pid → отображаемые имена ────────────────────────────────────

// servicesByPid возвращает службы (SERVICE_WIN32), сгруппированные по PID
// процесса. У share-процессов (svchost) несколько служб на один PID.
// Неуспех — не ошибка: карточка просто останется с именем svchost.exe.
func servicesByPid() map[uint32][]string {
	h, err := svc.OpenSCManager(nil, nil, svc.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil || h == 0 {
		return nil
	}
	defer svc.CloseServiceHandle(h)

	var buf []byte
	var needed, returned uint32
	for i := 0; i < 3; i++ { // 0: узнать размер → 1: прочитать (64 КБ обычно хватает)
		size := needed
		if size < 64<<10 {
			size = 64 << 10
		}
		buf = make([]byte, size)
		err = svc.EnumServicesStatusEx(h, svc.SC_ENUM_PROCESS_INFO,
			svc.SERVICE_WIN32, svc.SERVICE_STATE_ALL,
			buf, &needed, &returned, nil, nil)
		if err == nil {
			break
		}
		if returned == 0 && needed == 0 {
			return nil // не «MORE_DATA» — SCM недоступен и т.п.
		}
	}
	if err != nil || returned == 0 {
		return nil
	}
	// Раскладка буфера соответствует массиву ENUM_SERVICE_STATUS_PROCESSW:
	// зеркальная Go-структура даёт тот же размер с шагом (8-байтовое
	// выравнивание), что и C.
	recs := unsafe.Slice((*svc.ENUM_SERVICE_STATUS_PROCESSW)(unsafe.Pointer(&buf[0])), int(returned))
	out := make(map[uint32][]string, 64)
	for i := range recs {
		name := pwstrToString(recs[i].LpDisplayName)
		if name == "" {
			name = pwstrToString(recs[i].LpServiceName)
		}
		if name == "" {
			continue
		}
		pid := recs[i].ServiceStatusProcess.DwProcessId
		if pid <= 1 {
			continue
		}
		if !containsStr(out[pid], name) {
			out[pid] = append(out[pid], name)
		}
	}
	return out
}

// pwstrToString читает нультерминальную UTF-16 строку из PWSTR.
func pwstrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for n < 32768 { // защита от мусора без нуля
		if *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) == 0 {
			break
		}
		n++
	}
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(p)), n))
}

// ── кэш DNS: ip → домен ────────────────────────────────────────────────

var modDnsapi = windows.NewLazySystemDLL("dnsapi.dll")

var (
	procDnsGetCacheDataTable = modDnsapi.NewProc("DnsGetCacheDataTable")
	procDnsQueryW            = modDnsapi.NewProc("DnsQuery_W")
	procDnsRecordListFree    = modDnsapi.NewProc("DnsRecordListFree")
)

const (
	dnsTypeA     = 1
	dnsTypeAAAA  = 28
	dnsCacheOnly = 0x00000010 // DNS_QUERY_NO_WIRE_QUERY: отвечать только из кэша
	dnsFreeList  = 1          // DnsFreeRecordList
)

// dnsCacheEntry — DNS_CACHE_ENTRY: связный список записей кэша (имя + тип;
// сами данные достаём DnsQuery'ем только из кэша).
type dnsCacheEntry struct {
	next     *dnsCacheEntry
	name     *uint16
	wType    uint16
	wDataLen uint16
	dwFlags  uint32
}

// dnsRecord — DNS_RECORD (x64). Важно: Flags, dwTtl и dwReserved идут ДО
// объединения Data (данные A — по смещению 32; объединение выравнивается
// на 8 из-за указателей у SOA/PTR). Размер объединения не важен — идём
// по pNext, а не по размеру структуры.
type dnsRecord struct {
	next     *dnsRecord
	name     *uint16
	wType    uint16
	wDataLen uint16
	flags    uint32
	dwTtl    uint32
	reserved uint32
	data     [48]byte // объединение с запасом: A — data[0:4], AAAA — data[0:16]
}

// dnsCacheIPNames — ip → домен из кэша DNS Windows (только записи A/AAAA).
// Неуспех — не ошибка: карточка остаётся на reverse-DNS. Начиная с Win11
// 24H2 (сборки 26100+) перечисление кэша для непривилегированных процессов
// возвращает отказ (DnsGetCacheDataTable = FALSE, Get-DnsClientCache пуст) —
// там обогащение просто не срабатывает, работает запасной reverse-DNS.
func dnsCacheIPNames() map[string]string {
	var head *dnsCacheEntry
	r1, _, _ := procDnsGetCacheDataTable.Call(uintptr(unsafe.Pointer(&head)))
	if r1 == 0 || head == nil {
		return nil
	}
	out := make(map[string]string, 32)
	for e := head; e != nil; e = e.next {
		if e.wType != dnsTypeA && e.wType != dnsTypeAAAA {
			continue // нам интересны только адресные записи
		}
		name := pwstrToString(e.name)
		if name == "" {
			continue
		}
		if ip, ok := dnsQueryCachedIP(name, e.wType); ok {
			out[ip] = name
		}
	}
	return out
}

// dnsQueryCachedIP достаёт из кэша адрес для записи (без выхода в сеть).
func dnsQueryCachedIP(name string, typ uint16) (string, bool) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var recs *dnsRecord
	r1, _, _ := procDnsQueryW.Call(uintptr(unsafe.Pointer(namePtr)),
		uintptr(typ), dnsCacheOnly, 0,
		uintptr(unsafe.Pointer(&recs)), 0)
	if r1 != 0 || recs == nil {
		return "", false
	}
	defer procDnsRecordListFree.Call(uintptr(unsafe.Pointer(&recs)), dnsFreeList)

	for rec := recs; rec != nil; rec = rec.next {
		if rec.wType == dnsTypeA {
			return net.IPv4(rec.data[0], rec.data[1], rec.data[2], rec.data[3]).String(), true
		}
		if rec.wType == dnsTypeAAAA {
			return net.IP(append([]byte(nil), rec.data[:16]...)).String(), true
		}
	}
	return "", false
}

// ── «Расход за месяц»: страница настроек Windows ────────────────────────

// openDataUsage открывает страницу «Использование данных» (Параметры →
// Сеть и Интернет → Дополнительно → Использование данных): Windows сама
// ведёт точный учёт по приложениям за 30 дней, включая UDP.
func openDataUsage() error {
	// explorer без окна запускает URI настроек; код возврата не важен
	return exec.Command("explorer.exe", "ms-settings:datausage").Start()
}
