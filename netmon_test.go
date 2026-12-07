package main

import (
	"math"
	"testing"
	"time"
)

// TestWindowSpeed — три выборки по 1 МБ, каждая за 2 с: 3 МБ за 6 с =
// 4 Мбит/с. Старая формула делила на 4 с (от первой выборки до
// последней) и давала 6 Мбит/с; с двумя выборками — вдвое больше.
func TestWindowSpeed(t *testing.T) {
	now := time.Now()
	win := []sample{
		{t: now.Add(-4 * time.Second), dt: 2 * time.Second, down: 1e6, up: 5e5},
		{t: now.Add(-2 * time.Second), dt: 2 * time.Second, down: 1e6, up: 5e5},
		{t: now, dt: 2 * time.Second, down: 1e6, up: 5e5},
	}
	d, u := windowSpeed(win)
	if math.Abs(d-4) > 1e-9 || math.Abs(u-2) > 1e-9 {
		t.Errorf("windowSpeed = %.3f/%.3f, хочу 4/2", d, u)
	}
	// одна выборка (редкий опрос 10 с) — скорость за её собственный интервал
	d, _ = windowSpeed(win[2:])
	if math.Abs(d-4) > 1e-9 {
		t.Errorf("одна выборка: %.3f, хочу 4", d)
	}
	if d, u := windowSpeed(nil); d != 0 || u != 0 {
		t.Errorf("пустое окно: %v/%v", d, u)
	}
}

// TestIfRowCounted — в трафик идут только физические адаптеры в состоянии
// Up: туннели VPN, виртуальные адаптеры и фильтр-интерфейсы — нет.
func TestIfRowCounted(t *testing.T) {
	const hw, filt = 0x01, 0x02
	cases := []struct {
		name  string
		flags uint8
		typ   uint32
		oper  uint32
		want  bool
	}{
		{"Ethernet", hw, 6, 1, true},
		{"Wi-Fi", hw, 71, 1, true},
		{"мобильный модем", hw, 243, 1, true},
		{"Wi-Fi отключён", hw, 71, 2, false},
		{"WFP-фильтр поверх Ethernet", hw | filt, 6, 1, false},
		{"vEthernet Hyper-V/WSL", 0, 6, 1, false},
		{"туннель WireGuard/OpenVPN", 0, 53, 1, false},
		{"петля", 0, 24, 1, false},
		{"IP-туннель с флагом железа", hw, 131, 1, false},
	}
	for _, c := range cases {
		if got := ifRowCounted(c.flags, c.typ, c.oper); got != c.want {
			t.Errorf("%s: %v, хочу %v", c.name, got, c.want)
		}
	}
}
