//go:build linux || darwin

package main

// Трассировка под Linux/macOS: системный traceroute (-n — без DNS,
// чтобы хопы не зависели от резолвера). Если утилиты нет — честная
// ошибка, а не пустой ответ.

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var tracerouteHopRe = regexp.MustCompile(`^\s*(\d+)\s+(\S+)\s+(.*)$`)
var tracerouteMsRe = regexp.MustCompile(`([\d.]+)\s*ms`)

func traceroutePlatform(dst [4]byte, maxHops int) ([]tracerouteHop, error) {
	host := net.IP(dst[:]).String()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "traceroute",
		"-n", "-q", "1", "-w", "2", "-m", strconv.Itoa(maxHops), host)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s", T("icmp_timeout"))
		}
		// traceroute может вернуть ненулевой код при недостижимом хосте —
		// тогда разбираем то, что успел напечатать
		if len(out) == 0 {
			return nil, fmt.Errorf("%s", T("tracert_unavailable"))
		}
	}
	hops := make([]tracerouteHop, 0, maxHops)
	for _, line := range strings.Split(string(out), "\n") {
		m := tracerouteHopRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		h := tracerouteHop{N: n}
		addr := m[2]
		if addr == "*" {
			h.TimedOut = true
		} else {
			h.Addr = addr
			if ms := tracerouteMsRe.FindStringSubmatch(m[3]); ms != nil {
				if f, err := strconv.ParseFloat(ms[1], 64); err == nil {
					h.Ms = f
				}
			}
		}
		hops = append(hops, h)
	}
	if len(hops) == 0 {
		return nil, fmt.Errorf("%s", T("tracert_unavailable"))
	}
	return hops, nil
}
