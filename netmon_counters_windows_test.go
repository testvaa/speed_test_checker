//go:build windows

package main

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestNetCountersLive — живой GetIfTable2Ex на этой машине: вызов не
// падает, а в журнал теста выводится, какие адаптеры учтены (go test -v).
func TestNetCountersLive(t *testing.T) {
	got, err := netCounters()
	if err != nil {
		t.Fatalf("netCounters: %v", err)
	}
	var tbl *windows.MibIfTable2
	if err := windows.GetIfTable2Ex(windows.MibIfTableNormal, &tbl); err != nil {
		t.Fatalf("GetIfTable2Ex: %v", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(tbl))
	for _, r := range unsafe.Slice(&tbl.Table[0], tbl.NumEntries) {
		if r.OperStatus != 1 {
			continue
		}
		t.Logf("%-5v type=%-3d flags=%#02x in=%-12d %s",
			ifRowCounted(r.InterfaceAndOperStatusFlags, r.Type, r.OperStatus),
			r.Type, r.InterfaceAndOperStatusFlags, r.InOctets,
			windows.UTF16ToString(r.Alias[:]))
	}
	t.Logf("учтено интерфейсов: %d", len(got))
}
