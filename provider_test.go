package main

// Тесты сервисов замера: разбор ответов LibreSpeed и M-Lab, маска
// WebSocket, статистика задержки и выбор сервиса в конфиге.

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
)

func TestProviderConfig(t *testing.T) {
	if got := defaultConfig().Provider; got != provCloudflare {
		t.Errorf("по умолчанию %q, хочу cloudflare", got)
	}
	for in, want := range map[string]string{"": provCloudflare, "ookla": provCloudflare, "mlab": provMLab, "librespeed": provLibre} {
		c := Config{Provider: in}
		c.normalize()
		if c.Provider != want {
			t.Errorf("normalize(%q) = %q, хочу %q", in, c.Provider, want)
		}
	}
	for _, id := range providerIDs {
		if !validProvider(id) || providerName(id) == "" {
			t.Errorf("сервис %q: нет имени или не проходит проверку", id)
		}
		k := providerHintKey(id)
		if e, ok := i18nTable[k]; !ok || e[0] == "" || e[1] == "" {
			t.Errorf("подсказка %q для %q не переведена", k, id)
		}
	}
}

func TestLibreParseIP(t *testing.T) {
	cases := []struct {
		raw     string
		ip, isp string
		asn     int
	}{
		{`{"processedString":"217.217.244.9 - Unknown ISP","rawIspInfo":null}`, "217.217.244.9", "", 0},
		{`{"processedString":"1.2.3.4 - Rostelecom, RU (120 km)","rawIspInfo":""}`, "1.2.3.4", "Rostelecom", 0},
		{`{"processedString":"1.2.3.4 - x","rawIspInfo":{"ip":"1.2.3.4","org":"AS12389 PJSC Rostelecom"}}`, "1.2.3.4", "PJSC Rostelecom", 12389},
		{`{"processedString":"2a00:1450::1","rawIspInfo":null}`, "2a00:1450::1", "", 0},
	}
	for _, c := range cases {
		var r libreIP
		if err := json.Unmarshal([]byte(c.raw), &r); err != nil {
			t.Fatal(err)
		}
		ip, isp, asn := libreParseIP(r)
		if ip != c.ip || isp != c.isp || asn != c.asn {
			t.Errorf("%s → %q %q %d, хочу %q %q %d", c.raw, ip, isp, asn, c.ip, c.isp, c.asn)
		}
	}
}

func TestLibreServer(t *testing.T) {
	s := lsServer{Name: "Amsterdam, Netherlands (Clouvider)", Server: "https://ams.example/backend", DlURL: "garbage.php"}
	if got := s.url(s.DlURL); got != "https://ams.example/backend/garbage.php" {
		t.Errorf("url = %q", got)
	}
	s2 := lsServer{Server: "https://x.example/", PingURL: "backend/empty.php"}
	if got := s2.url(s2.PingURL); got != "https://x.example/backend/empty.php" {
		t.Errorf("url со слэшем = %q", got)
	}
	if got := s.city(); got != "Amsterdam" {
		t.Errorf("city = %q", got)
	}
	// 25 МиБ → ckSize=25, 1 байт → хотя бы 1
	ep := s.ep()
	if u := ep.down(25 << 20); !bytes.Contains([]byte(u), []byte("ckSize=25&")) {
		t.Errorf("down(25 МиБ) = %q", u)
	}
	if u := ep.down(1); !bytes.Contains([]byte(u), []byte("ckSize=1&")) {
		t.Errorf("down(1) = %q", u)
	}
}

func TestMLabSite(t *testing.T) {
	for in, want := range map[string]string{
		"mlab1-fra05.mlab-oti.measurement-lab.org":                      "FRA",
		"ndt-hel396982-23e4cda0.googleoim.autojoin.measurement-lab.org": "HEL",
		"weird.example": "",
	} {
		if got := mlabSite(in); got != want {
			t.Errorf("mlabSite(%q) = %q, хочу %q", in, got, want)
		}
	}
}

func TestWSMask(t *testing.T) {
	key := [4]byte{1, 2, 3, 4}
	src := []byte("ndt7 upload payload, not a multiple of eight bytes!")
	dst := make([]byte, len(src))
	wsMask(dst, src, key)
	for i := range src {
		if dst[i] != src[i]^key[i%4] {
			t.Fatalf("байт %d: %x, хочу %x", i, dst[i], src[i]^key[i%4])
		}
	}
	wsMask(dst, dst, key) // повторная маска возвращает исходное
	if !bytes.Equal(dst, src) {
		t.Error("двойная маска не вернула исходные байты")
	}
}

func TestLatencyStats(t *testing.T) {
	avg, jit := latencyStats([]float64{10, 14, 12})
	if math.Abs(avg-12) > 1e-9 || math.Abs(jit-3) > 1e-9 {
		t.Errorf("avg=%v jitter=%v, хочу 12 и 3", avg, jit)
	}
	if a, j := latencyStats(nil); a != 0 || j != 0 {
		t.Error("пустая выборка должна давать нули")
	}
}
