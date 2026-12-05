//go:build windows

package main

// Трассировка нативным ICMP: на каждый хоп один эхо-запрос с TTL = номер
// хопа. Маршрутизатор, сбросивший пакет, отвечает ICMP Time Exceeded,
// который IcmpSendEcho отдаёт как статус IP_TTL_EXPIRED_TRANSIT вместе с
// адресом этого маршрутизатора.

import (
	"encoding/binary"
	"net"
	"time"
)

func traceroutePlatform(dst [4]byte, maxHops int) ([]tracerouteHop, error) {
	hops := make([]tracerouteHop, 0, maxHops)
	timeouts := 0
	for ttl := 1; ttl <= maxHops; ttl++ {
		status, ms, addr, err := icmpEchoV4(dst, ttl, 1500*time.Millisecond)
		if err != nil {
			return hops, err
		}
		h := tracerouteHop{N: ttl}
		switch status {
		case icmpStatSuccess:
			// адресат ответил — путь дописан до конца
			h.Addr = u32ToIP(addr)
			h.Ms = ms
			hops = append(hops, h)
			return hops, nil
		case icmpStatTTLTransit, icmpStatTTLReassem:
			h.Addr = u32ToIP(addr)
			h.Ms = ms
			timeouts = 0
		default:
			// таймаут или другой сбой на этом хопе
			h.TimedOut = true
			timeouts++
		}
		hops = append(hops, h)
		if timeouts >= 3 {
			break // дальше глухо — не молотим впустую
		}
	}
	return hops, nil
}

// u32ToIP — адрес из ICMP_ECHO_REPLY.Address: тот же порядок байт,
// в котором IcmpSendEcho принимает адрес назначения.
func u32ToIP(v uint32) string {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return net.IP(b[:]).String()
}
