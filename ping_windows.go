//go:build windows

package main

// pingOnce под Windows: один ICMP-пинг через Windows API (IcmpSendEcho из
// iphlpapi.dll) — не требует прав администратора и не зависит от локали,
// в отличие от разбора вывода ping.exe.

import (
	"encoding/binary"
	"fmt"
	"net"
	"syscall"
	"time"
	"unsafe"
)

var (
	modIphlpapi         = syscall.NewLazyDLL("iphlpapi.dll")
	procIcmpCreateFile  = modIphlpapi.NewProc("IcmpCreateFile")
	procIcmpCloseHandle = modIphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = modIphlpapi.NewProc("IcmpSendEcho")
)

// icmpEchoReply — layout ICMP_ECHO_REPLY (x64), читаем только статус и RTT.
type icmpEchoReply struct {
	Address  uint32
	Status   uint32
	RTT      uint32
	DataSize uint16
	Reserved uint16
	Data     uintptr
	Ttl      uint8
	Tos      uint8
	Flags    uint8
	OptSize  uint8
	_        uint32
	OptData  uintptr
}

// ipOptionInformation — layout IP_OPTION_INFORMATION (x64): задаёт TTL
// исходящего эха (для трассировки — нарастающий номер хопа).
type ipOptionInformation struct {
	Ttl         uint8
	Tos         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// коды статусов IP_STATUS из iphlpapi (doc: IP_STATUS_BASE = 11000)
const (
	icmpStatSuccess       = 0
	icmpStatTimedOut      = 11010
	icmpStatTTLTransit    = 11013 // TTL истёк в пути — ответ от маршрутизатора
	icmpStatTTLReassem    = 11014
	icmpStatDestUnreach   = 11002
	icmpStatDestHostUnreach = 11003
	icmpStatDestProtoUnreach = 11004
)

var icmpStatuses = map[uint32]string{
	11002: "icmp_unreachable",
	11003: "icmp_unreachable",
	11004: "icmp_unreachable",
	11010: "icmp_timeout",
	11013: "icmp_ttl_expired",
	11014: "icmp_ttl_expired",
	11050: "icmp_general",
}

// resolveIPv4 — адрес хоста в виде 4 байт для IcmpSendEcho: LiteralIP берём
// как есть, имя — через первый IPv4 из net.LookupIP.
func resolveIPv4(host string) ([4]byte, error) {
	var zero [4]byte
	ip := net.ParseIP(host)
	if ip == nil {
		addrs, err := net.LookupIP(host)
		if err != nil {
			return zero, fmt.Errorf(T("ping_resolve_err"), host, err)
		}
		for _, a := range addrs {
			if v4 := a.To4(); v4 != nil {
				ip = v4
				break
			}
		}
		if ip == nil {
			return zero, fmt.Errorf(T("ping_no_ipv4"), host)
		}
	}
	b4 := ip.To4()
	if b4 == nil {
		return zero, fmt.Errorf(T("ping_need_ipv4"), host)
	}
	var out [4]byte
	copy(out[:], b4)
	return out, nil
}

// icmpEchoV4 — один ICMP-эхо-запрос с заданным TTL. Возвращает статус
// IP_STATUS (0 — ответ от адресата; icmpStatTTLTransit — ответ от
// промежуточного маршрутизатора для трассировки), RTT в дробных мс
// (IcmpSendEcho отдаёт целые мс, у sub-мс ответов там 0 — поэтому время
// замеряем по часам: вызов блокируется ровно на время обмена).
func icmpEchoV4(addr [4]byte, ttl int, timeout time.Duration) (uint32, float64, uint32, error) {
	handle, _, _ := procIcmpCreateFile.Call()
	if handle == 0 || handle == ^uintptr(0) {
		return 0, 0, 0, fmt.Errorf("%s", T("ping_icmp_denied"))
	}
	defer procIcmpCloseHandle.Call(handle)

	payload := []byte("speedtesttrayping")
	req := make([]byte, len(payload))
	copy(req, payload)
	buf := make([]byte, int(unsafe.Sizeof(icmpEchoReply{}))+len(payload)+64)
	opt := ipOptionInformation{Ttl: uint8(ttl)}
	start := time.Now()
	r, _, _ := procIcmpSendEcho.Call(
		handle,
		uintptr(binary.LittleEndian.Uint32(addr[:])),
		uintptr(unsafe.Pointer(&req[0])),
		uintptr(len(req)),
		uintptr(unsafe.Pointer(&opt)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(timeout.Milliseconds()),
	)
	elapsed := time.Since(start).Seconds() * 1000
	if r == 0 {
		return 0, 0, 0, fmt.Errorf("%s", T("ping_no_reply"))
	}
	reply := (*icmpEchoReply)(unsafe.Pointer(&buf[0]))
	return reply.Status, elapsed, reply.Address, nil
}

// pingOnce — обычный пинг с полным TTL: отвечает только адресат.
func pingOnce(host string, timeout time.Duration) (float64, error) {
	addr, err := resolveIPv4(host)
	if err != nil {
		return -1, err
	}
	status, ms, _, err := icmpEchoV4(addr, 128, timeout)
	if err != nil {
		return -1, err
	}
	if status != icmpStatSuccess {
		if s, ok := icmpStatuses[status]; ok {
			return -1, fmt.Errorf("%s", T(s))
		}
		return -1, fmt.Errorf(T("ping_icmp_status"), status)
	}
	return ms, nil
}
