//go:build linux || darwin

package main

// pingOnce под Linux/macOS: системный ping (на macOS он setuid, на Linux
// обычно есть у всех). Разбираем RTT из вывода «time=NN ms» — эта часть
// вывода iputils/Apple ping не локализуется.

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"time"
)

var pingRTTRe = regexp.MustCompile(`time[=<]\s*([\d.]+)\s*ms`)

// resolveIPv4 — адрес хоста в виде 4 байт (для nettools): LiteralIP берём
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

func pingOnce(host string, timeout time.Duration) (float64, error) {
	secs := int(timeout.Seconds())
	if secs < 1 {
		secs = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+2*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		// macOS: -t — таймаут в секундах на весь пинг
		cmd = exec.CommandContext(ctx, "ping", "-c", "1", "-t", strconv.Itoa(secs), host)
	} else {
		// iputils: -W — таймаут ответа в секундах
		cmd = exec.CommandContext(ctx, "ping", "-c", "1", "-W", strconv.Itoa(secs), host)
	}

	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return -1, fmt.Errorf("%s", T("icmp_timeout"))
	}
	if err != nil {
		// ping возвращает ошибку и при потере пакета — смотрим, есть ли RTT
		if m := pingRTTRe.FindSubmatch(out); m != nil {
			// пакет ушёл и вернулся, несмотря на код возврата
		} else {
			return -1, fmt.Errorf("%s", T("ping_no_reply"))
		}
	}
	m := pingRTTRe.FindSubmatch(out)
	if m == nil {
		return -1, fmt.Errorf("%s", T("ping_no_reply"))
	}
	f, err := strconv.ParseFloat(string(m[1]), 64)
	if err != nil {
		return -1, fmt.Errorf("%s", T("ping_no_reply"))
	}
	return f, nil
}
