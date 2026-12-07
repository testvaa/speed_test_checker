//go:build windows

package main

// netmon_counters_windows.go — счётчики трафика по физическим адаптерам.
//
// Раньше суммировались все интерфейсы, кроме петли: при VPN один и тот же
// трафик считался дважды (туннель + физический адаптер), а виртуальные
// адаптеры Hyper-V/WSL/VirtualBox добавляли локальный обмен как
// «интернет». GetIfTable2 отдаёт флаг HardwareInterface — его и берём
// (плюс отсекаем фильтр-интерфейсы WFP/NDIS, дублирующие счётчики).

import (
	"strconv"
	"unsafe"

	"github.com/shirou/gopsutil/v4/net"
	"golang.org/x/sys/windows"
)

func netCounters() (map[string][2]uint64, error) {
	var tbl *windows.MibIfTable2
	if err := windows.GetIfTable2Ex(windows.MibIfTableNormal, &tbl); err != nil {
		appLogf("netmon: GetIfTable2Ex: %v — запасной путь gopsutil", err)
		return netCountersAll()
	}
	defer windows.FreeMibTable(unsafe.Pointer(tbl))
	rows := unsafe.Slice(&tbl.Table[0], tbl.NumEntries)
	out := make(map[string][2]uint64, 4)
	for i := range rows {
		r := &rows[i]
		if !ifRowCounted(r.InterfaceAndOperStatusFlags, r.Type, r.OperStatus) {
			continue
		}
		out[strconv.FormatUint(r.InterfaceLuid, 16)] = [2]uint64{r.InOctets, r.OutOctets}
	}
	return out, nil
}

// netCountersAll — все интерфейсы, кроме петли (запасной путь).
func netCountersAll() (map[string][2]uint64, error) {
	stats, err := net.IOCounters(true)
	if err != nil {
		return nil, err
	}
	out := map[string][2]uint64{}
	for _, s := range stats {
		if isLoopbackName(s.Name) {
			continue
		}
		out[s.Name] = [2]uint64{s.BytesRecv, s.BytesSent}
	}
	return out, nil
}
