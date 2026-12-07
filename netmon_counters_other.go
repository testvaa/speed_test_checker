//go:build !windows

package main

import "github.com/shirou/gopsutil/v4/net"

// netCounters — все интерфейсы, кроме петли (linux/macOS: фильтра по
// «железным» адаптерам как в GetIfTable2 нет).
func netCounters() (map[string][2]uint64, error) {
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
