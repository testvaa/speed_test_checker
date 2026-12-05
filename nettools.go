package main

// nettools.go — классические утилиты сетевого инженера как инструменты
// ИИ-агента: tracert_host, nslookup_host, check_port, net_users.
// Всё нативное (без ping.exe/tracert.exe), чтобы наблюдение агента было
// честным выводом конкретного инструмента, а не фантазией модели.

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ── tracert_host ────────────────────────────────────────────────────

// tracerouteHop — один хоп трассировки.
type tracerouteHop struct {
	N        int     `json:"n"`
	Addr     string  `json:"addr,omitempty"`
	Ms       float64 `json:"ms,omitempty"`
	TimedOut bool    `json:"timedOut,omitempty"`
}

const tracerouteMaxHops = 15

// tracerouteHost — трассировка до хоста (имя или IP), платформенный
// исполнитель — traceroutePlatform (nettools_tracert_*.go).
func tracerouteHost(host string) ([]tracerouteHop, string, error) {
	if !validHost(host) {
		return nil, "", fmt.Errorf(T("err_bad_host"), host)
	}
	dst, err := resolveIPv4(host)
	if err != nil {
		return nil, "", err
	}
	hops, err := traceroutePlatform(dst, tracerouteMaxHops)
	return hops, net.IP(dst[:]).String(), err
}

// obsTracert — человекочитаемое наблюдение для агента.
func obsTracert(host string) (string, error) {
	hops, ip, err := tracerouteHost(host)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	reached := len(hops) > 0 && !hops[len(hops)-1].TimedOut &&
		hops[len(hops)-1].Addr == ip
	fmt.Fprintf(&b, "%s %s (%s):\n", T("tracert_header"), host, ip)
	for _, h := range hops {
		if h.TimedOut {
			fmt.Fprintf(&b, T("tracert_hop_timeout")+"\n", h.N)
			continue
		}
		fmt.Fprintf(&b, T("tracert_hop")+"\n", h.N, h.Addr, fmtMs(h.Ms))
	}
	if reached {
		fmt.Fprintf(&b, "%s", T("tracert_done"))
	} else {
		fmt.Fprintf(&b, "%s", T("tracert_incomplete"))
	}
	return b.String(), nil
}

// ── nslookup_host ───────────────────────────────────────────────────

// obsNslookup — A/AAAA/CNAME для имени; для IP — обратная запись (PTR).
func obsNslookup(host string) (string, error) {
	if !validHost(host) {
		return "", fmt.Errorf(T("err_bad_host"), host)
	}
	ip := net.ParseIP(host)
	if ip != nil {
		names, err := net.LookupAddr(host)
		if err != nil || len(names) == 0 {
			return fmt.Sprintf(T("nslookup_no_ptr"), host), nil
		}
		for i := range names {
			names[i] = strings.TrimSuffix(names[i], ".")
		}
		return fmt.Sprintf(T("nslookup_ptr"), host, strings.Join(names, ", ")), nil
	}
	addrs, err := net.LookupIP(host)
	if err != nil {
		return "", fmt.Errorf(T("nslookup_fail"), host, err)
	}
	var v4, v6 []string
	for _, a := range addrs {
		s := a.String()
		if a.To4() != nil {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}
	if len(v4)+len(v6) == 0 {
		return fmt.Sprintf(T("nslookup_no_records"), host), nil
	}
	var parts []string
	if len(v4) > 0 {
		parts = append(parts, "A: "+strings.Join(v4, ", "))
	}
	if len(v6) > 0 {
		parts = append(parts, "AAAA: "+strings.Join(v6, ", "))
	}
	if cname, err := net.LookupCNAME(host); err == nil && cname != "" {
		cname = strings.TrimSuffix(cname, ".")
		if cname != host {
			parts = append(parts, "CNAME: "+cname)
		}
	}
	return fmt.Sprintf(T("nslookup_ok"), host, strings.Join(parts, "; ")), nil
}

// ── check_port ──────────────────────────────────────────────────────

// obsCheckPort — TCP-подключение к host:port с таймаутом 3 с.
func obsCheckPort(host string, port int) (string, error) {
	if !validHost(host) {
		return "", fmt.Errorf(T("err_bad_host"), host)
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("%s", T("port_bad_range"))
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return fmt.Sprintf(T("port_closed"), addr, err), nil
	}
	ms := time.Since(start).Seconds() * 1000
	conn.Close()
	return fmt.Sprintf(T("port_open"), addr, fmtMs(ms)), nil
}

// ── net_users (формат наблюдения) ───────────────────────────────────

// fmtBytesShort — человекочитаемый объём/скорость: КБ/МБ/ГБ.
func fmtBytesShort(v float64) string {
	switch {
	case v >= 1<<30:
		return strconv.FormatFloat(v/(1<<30), 'f', 1, 64) + " ГБ"
	case v >= 1<<20:
		return strconv.FormatFloat(v/(1<<20), 'f', 1, 64) + " МБ"
	case v >= 1024:
		return strconv.Itoa(int(v/1024+0.5)) + " КБ"
	default:
		return strconv.Itoa(int(v+0.5)) + " Б"
	}
}

// netUsersObs — топ процессов с сетевой активностью прямо сейчас.
// Сборщик общий с карточкой «кто потребляет интернет» (ProcNet.Collect).
func netUsersObs(p *ProcNet) string {
	resp := p.Collect()
	if len(resp.Procs) == 0 {
		return fmt.Sprintf("%s", T("net_users_empty"))
	}
	rows := append([]procRec(nil), resp.Procs...)
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Bps != rows[j].Bps {
			return rows[i].Bps > rows[j].Bps
		}
		return rows[i].Conns > rows[j].Conns
	})
	const top = 5
	if len(rows) > top {
		rows = rows[:top]
	}
	var parts []string
	for _, r := range rows {
		name := r.Label
		if name == "" {
			name = r.Name
		}
		detail := fmt.Sprintf(T("net_users_row_conns"), r.Conns)
		if r.Bps >= 1024 {
			detail += ", ≈" + fmtBytesShort(r.Bps) + "/" + T("net_users_per_sec")
		}
		if len(r.Hosts) > 0 {
			more := ""
			if r.HostsMore > 0 {
				more = " +" + strconv.Itoa(r.HostsMore)
			}
			detail += " (" + strings.Join(r.Hosts, ", ") + more + ")"
		}
		parts = append(parts, name+" — "+detail)
	}
	head := fmt.Sprintf(T("net_users_header"), len(resp.Procs))
	return head + "\n" + strings.Join(parts, "\n")
}
