package main

import "testing"

// ── разбор «netsh wlan show networks mode=bssid» ────────────────────

const wsNetsEn = `Interface name : Wi-Fi
There are 6 networks currently visible.

SSID 1 : HomeNet
    Network type            : Infrastructure
    Authentication          : WPA2-Personal
    Encryption              : CCMP
    BSSID 1 : A0:AB:1B:60:34:D6
         Signal             : 80%
         Radio type         : 802.11n
         Channel            : 6
    BSSID 2 : A0:AB:1B:60:34:D8
         Signal             : 76%
         Radio type         : 802.11ac
         Channel            : 40

SSID 2 : Neighbor_5G
    Network type            : Infrastructure
    Authentication          : WPA3
    BSSID 1 : 3C:37:12:AA:BB:CC
         Signal             : 40%
         Radio type         : 802.11ax
         Channel            : 52

SSID 3 :
    Network type            : Infrastructure
    BSSID 1 : AA:BB:CC:DD:EE:01
         Signal             : 30%
         Channel            : 1
`

const wsNetsRu = `Имя интерфейса: Wi-Fi
Сейчас видимых сетей: 2

SSID 1 : МояСеть
    Тип сети: Инфраструктура
    Проверка подлинности: WPA2-Personal
    Шифрование: CCMP
    BSSID 1: C8:3A:35:11:22:33
         Тип радиосигнала: 802.11n
         Тип точки доступа: Точка доступа
         Сигнал: 66%
         Канал: 11

SSID 2 :
    Тип сети: Инфраструктура
    BSSID 1: AA:BB:CC:DD:EE:01
         Сигнал: 30%
         Канал: 1
`

func TestParseWifiNetworksEn(t *testing.T) {
	nets := parseWifiNetworks(wsNetsEn)
	if len(nets) != 4 {
		t.Fatalf("parseWifiNetworks(en) = %d сетей, хочу 4", len(nets))
	}
	// у HomeNet две точки на разных полосах
	if nets[0].SSID != "HomeNet" || nets[0].Channel != 6 || nets[0].Band != "2.4" ||
		nets[0].SignalPct != 80 || nets[0].BSSID != "a0:ab:1b:60:34:d6" {
		t.Errorf("nets[0] = %+v, хочу HomeNet ch6 2.4 80%%", nets[0])
	}
	if nets[1].SSID != "HomeNet" || nets[1].Channel != 40 || nets[1].Band != "5" {
		t.Errorf("nets[1] = %+v, хочу HomeNet ch40 5", nets[1])
	}
	if nets[2].SSID != "Neighbor_5G" || nets[2].Channel != 52 || nets[2].Band != "5" {
		t.Errorf("nets[2] = %+v, хочу Neighbor_5G ch52 5", nets[2])
	}
	// скрытая сеть: пустой SSID, но канал учитывается
	if nets[3].SSID != "" || nets[3].Channel != 1 || nets[3].Band != "2.4" {
		t.Errorf("nets[3] = %+v, хочу скрытую ch1 2.4", nets[3])
	}
}

func TestParseWifiNetworksRu(t *testing.T) {
	nets := parseWifiNetworks(wsNetsRu)
	if len(nets) != 2 {
		t.Fatalf("parseWifiNetworks(ru) = %d сетей, хочу 2", len(nets))
	}
	if nets[0].SSID != "МояСеть" || nets[0].Channel != 11 || nets[0].SignalPct != 66 ||
		nets[0].Band != "2.4" {
		t.Errorf("nets[0] = %+v, хочу МояСеть ch11 66%% 2.4", nets[0])
	}
	if nets[1].SSID != "" || nets[1].Channel != 1 {
		t.Errorf("nets[1] = %+v, хочу скрытую ch1", nets[1])
	}
}

func TestParseWifiNetworksJunk(t *testing.T) {
	// BSSID-строка без MAC и мусор не должны рождать сети
	out := "SSID 1 : X\nBSSID 1 : not-a-mac\nSignal : 50%\nChannel : 6\n\n" +
		"BSSID 1 : zz\nChannel : 9\nSignal : 10%\n"
	if nets := parseWifiNetworks(out); len(nets) != 0 {
		t.Errorf("parseWifiNetworks(мусор) = %d сетей, хочу 0", len(nets))
	}
	if nets := parseWifiNetworks(""); len(nets) != 0 {
		t.Errorf("parseWifiNetworks(пусто) = %d сетей, хочу 0", len(nets))
	}
}

func TestWsLocationBlocked(t *testing.T) {
	// URI настроек одинаков во всех локалях — по нему узнаём запрет
	const loc = "ms-settings:privacy-location"
	if !wsLocationBlocked("Ошибка\n"+loc+"\nещё") {
		t.Errorf("wsLocationBlocked(с URI) = false, хочу true")
	}
	if wsLocationBlocked("Interface name : Wi-Fi\nThere are 5 networks") {
		t.Errorf("wsLocationBlocked(обычный вывод) = true, хочу false")
	}
	if wsLocationBlocked("") {
		t.Errorf("wsLocationBlocked(пусто) = true, хочу false")
	}
}

// ── разбор «netsh wlan show interfaces» ─────────────────────────────

const wsIfaceEn = `Name                   : Wi-Fi
Description            : Intel(R) Wi-Fi 6 AX201 160MHz
GUID                   : xxx
Physical Address       : aa:bb:cc:dd:ee:ff
State                  : connected
SSID                   : HomeNet
BSSID                  : a0:ab:1b:60:34:d6
Radio type             : 802.11ax
Channel                : 44
Signal                 : 86%
`

const wsIfaceRu = `Имя                   : Wi-Fi
Описание              : MediaTek Wi-Fi 6 MT7921
Состояние             : подключен
SSID                  : МояСеть
Тип радиосигнала      : 802.11ax
Канал                 : 100
Сигнал                : 42%
`

func TestParseWifiIface(t *testing.T) {
	cur, ok := parseWifiIface(wsIfaceEn)
	if !ok || cur.SSID != "HomeNet" || cur.Channel != 44 ||
		cur.Band != "5" || cur.SignalPct != 86 {
		t.Errorf("parseWifiIface(en) = (%+v, %v), хочу HomeNet ch44 5 86%%", cur, ok)
	}
	cur, ok = parseWifiIface(wsIfaceRu)
	if !ok || cur.SSID != "МояСеть" || cur.Channel != 100 ||
		cur.Band != "5" || cur.SignalPct != 42 {
		t.Errorf("parseWifiIface(ru) = (%+v, %v), хочу МояСеть ch100 5 42%%", cur, ok)
	}
	if _, ok = parseWifiIface("Name : Wi-Fi\nState : disconnected\n"); ok {
		t.Errorf("parseWifiIface(отключен) = ok, хочу false")
	}
	if _, ok = parseWifiIface(""); ok {
		t.Errorf("parseWifiIface(пусто) = ok, хочу false")
	}
}

// ── полосы, веса, нагрузка ──────────────────────────────────────────

func TestWifiFreqToCh(t *testing.T) {
	cases := []struct {
		khz  uint32
		band string
		ch   int
	}{
		{2412000, "2.4", 1}, {2437000, "2.4", 6}, {2472000, "2.4", 13},
		{2484000, "2.4", 14}, // канал 14 — только Япония
		{5180000, "5", 36}, {5190000, "5", 38},
		{5500000, "5", 100}, {5825000, "5", 165},
		{5955000, "6", 1}, {6135000, "6", 37},
		{0, "", 0}, {2411000, "", 0}, {2490000, "", 0}, {5900000, "", 0},
	}
	for _, c := range cases {
		band, ch := wifiFreqToCh(c.khz)
		if band != c.band || ch != c.ch {
			t.Errorf("wifiFreqToCh(%d) = (%q,%d), хочу (%q,%d)", c.khz, band, ch, c.band, c.ch)
		}
	}
}

func TestWifiDbmToPct(t *testing.T) {
	cases := []struct {
		dbm int32
		pct int
	}{{-40, 100}, {-50, 100}, {-75, 50}, {-90, 20}, {-100, 0}, {-110, 0}}
	for _, c := range cases {
		if got := wifiDbmToPct(c.dbm); got != c.pct {
			t.Errorf("wifiDbmToPct(%d) = %d, хочу %d", c.dbm, got, c.pct)
		}
	}
}

func TestClassifyBand(t *testing.T) {
	cases := []struct {
		ch   int
		band string
	}{{1, "2.4"}, {6, "2.4"}, {13, "2.4"}, {14, "2.4"},
		{0, ""}, {15, ""}, {31, ""},
		{32, "5"}, {36, "5"}, {64, "5"}, {100, "5"}, {144, "5"}, {165, "5"}, {177, "5"},
		{178, "6"}, {233, "6"}, {300, ""}}
	for _, c := range cases {
		if got := classifyBand(c.ch); got != c.band {
			t.Errorf("classifyBand(%d) = %q, хочу %q", c.ch, got, c.band)
		}
	}
}

func TestWsLoadAt(t *testing.T) {
	nets := []wifiBss{
		{SSID: "a", Channel: 6, SignalPct: 90, Band: "2.4"},
		{SSID: "b", Channel: 4, SignalPct: 80, Band: "2.4"},
		{SSID: "c", Channel: 36, SignalPct: 90, Band: "5"},
	}
	// ch6: своя сеть (1×0.85) + сосед через 2 канала (0.45×0.716)
	load, co := wsLoadAt("2.4", 6, nets)
	want := wsOverlapW24(0)*wsSigW(90) + wsOverlapW24(2)*wsSigW(80)
	if load-want > 1e-9 || load-want < -1e-9 || co != 1 {
		t.Errorf("wsLoadAt(2.4,6) = (%.3f, %d), хочу (%.3f, 1)", load, co, want)
	}
	// ch6 и ch11 — соседи через 5 каналов на 2.4: не мешают
	load, co = wsLoadAt("2.4", 11, nets)
	if load != 0 || co != 0 {
		t.Errorf("wsLoadAt(2.4,11) = (%.3f, %d), хочу (0, 0)", load, co)
	}
	// на 5 ГГц сосед через 4 канала даёт 0.1
	load, _ = wsLoadAt("5", 40, nets)
	if want := wsOverlapW5(4) * wsSigW(90); load-want > 1e-9 {
		t.Errorf("wsLoadAt(5,40) = %.3f, хочу %.3f", load, want)
	}
	// чужая полоса не учитывается
	if l, _ := wsLoadAt("5", 6, nets); l != 0 {
		t.Errorf("wsLoadAt(5,6) = %.3f, хочу 0 (2.4-сеть в полосе 5)", l)
	}
	if wsLoadPct(wsLoadRef) != 100 || wsLoadPct(0) != 0 {
		t.Errorf("wsLoadPct: %d/%d, хочу 100/0", wsLoadPct(wsLoadRef), wsLoadPct(0))
	}
}

func TestWsBestOf(t *testing.T) {
	// все кандидаты свободны → детерминированно меньший номер
	ch, load, _ := wsBestOf("2.4", wsCandidates24, nil)
	if ch != 1 || load != 0 {
		t.Errorf("wsBestOf(пусто) = (%d, %.3f), хочу (1, 0)", ch, load)
	}
	// 6 занят, 1/11 свободны → 1 (меньший номер при равенстве)
	nets := []wifiBss{{SSID: "x", Channel: 6, SignalPct: 90, Band: "2.4"}}
	if ch, _, _ = wsBestOf("2.4", wsCandidates24, nets); ch != 1 {
		t.Errorf("wsBestOf(занят 6) = %d, хочу 1", ch)
	}
	// 11 чуть свободнее 1 → 11
	nets = append(nets, wifiBss{SSID: "y", Channel: 2, SignalPct: 70, Band: "2.4"})
	if ch, _, _ = wsBestOf("2.4", wsCandidates24, nets); ch != 11 {
		t.Errorf("wsBestOf(2 у ch1) = %d, хочу 11", ch)
	}
}

// ── рекомендации ────────────────────────────────────────────────────

func recCodes(recs []ndRec) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.Code
	}
	return out
}

func hasRec(recs []ndRec, code string) (ndRec, bool) {
	for _, r := range recs {
		if r.Code == code {
			return r, true
		}
	}
	return ndRec{}, false
}

func TestAnalyzeWifiMove(t *testing.T) {
	// текущий канал 6 забит: 4 сильные сети → переход на 1, серьёзный sev
	nets := []wifiBss{}
	for _, mac := range []string{"aa:00", "aa:01", "aa:02", "aa:03"} {
		nets = append(nets, wifiBss{SSID: mac, Channel: 6, SignalPct: 90, Band: "2.4"})
	}
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, recs, _ := analyzeWifi(cur, nets, nil)
	r, ok := hasRec(recs, "wf_move")
	if !ok {
		t.Fatalf("analyzeWifi(занятый канал) recs = %v, хочу wf_move", recCodes(recs))
	}
	if r.Sev != 3 || r.argI("ch") != 1 || r.argI("cur") != 6 || r.argI("nets") != 4 {
		t.Errorf("wf_move = %+v, хочу ch=1 cur=6 nets=4 sev=3", r)
	}
	if _, ok := hasRec(recs, "wf_band5"); ok {
		t.Errorf("band5 подсказка без полосы 5 в эфире? recs = %v", recCodes(recs))
	}
}

func TestAnalyzeWifiKeep(t *testing.T) {
	// вокруг чисто, текущий канал свободен → остаться
	nets := []wifiBss{{SSID: "a", Channel: 1, SignalPct: 90, Band: "2.4"}}
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 11, Band: "2.4", SignalPct: 80}
	_, recs, _ := analyzeWifi(cur, nets, nil)
	r, ok := hasRec(recs, "wf_keep")
	if !ok || r.Sev != 1 || r.argI("ch") != 11 {
		t.Errorf("analyzeWifi(свободный канал) = %v, хочу wf_keep ch=11", recCodes(recs))
	}
	if _, ok := hasRec(recs, "wf_move"); ok {
		t.Errorf("не надо wf_move при чистом эфире: %v", recCodes(recs))
	}
}

func TestAnalyzeWifiBand5Hint(t *testing.T) {
	// 2.4 плотная на 1/6/11, 5 ГГц почти пустая → подсказка про 5 ГГц
	nets := []wifiBss{
		{SSID: "a", Channel: 1, SignalPct: 90, Band: "2.4"},
		{SSID: "b", Channel: 6, SignalPct: 90, Band: "2.4"},
		{SSID: "c", Channel: 11, SignalPct: 90, Band: "2.4"},
		{SSID: "d", Channel: 100, SignalPct: 20, Band: "5"},
	}
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	bands, recs, _ := analyzeWifi(cur, nets, nil)
	if _, ok := hasRec(recs, "wf_band5"); !ok {
		t.Errorf("хочу подсказку wf_band5, есть %v", recCodes(recs))
	}
	if r, _ := hasRec(recs, "wf_band5"); r.argI("ch") != 36 {
		t.Errorf("wf_band5 ch = %d, хочу 36 (первый не-DFS)", r.argI("ch"))
	}
	// полоса 6 не появляется без сетей 6 ГГц
	if wsBandRow(bands, "6") != nil {
		t.Errorf("полоса 6 без сетей 6 ГГц не нужна")
	}
}

func TestAnalyzeWifiNotConnected(t *testing.T) {
	// нет подключения — лучшие каналы обеих полос
	nets := []wifiBss{{SSID: "a", Channel: 6, SignalPct: 90, Band: "2.4"}}
	_, recs, _ := analyzeWifi(nil, nets, nil)
	if len(recs) != 2 || recs[0].Code != "wf_best" || recs[1].Code != "wf_best" {
		t.Fatalf("analyzeWifi(не подключены) = %v, хочу два wf_best", recCodes(recs))
	}
	if recs[0].Args["band"] != "2.4" || recs[0].argI("ch") != 1 {
		t.Errorf("первый wf_best = %+v, хочу band 2.4 ch 1", recs[0])
	}
	if recs[1].Args["band"] != "5" || recs[1].argI("ch") != 36 {
		t.Errorf("второй wf_best = %+v, хочу band 5 ch 36", recs[1])
	}

	// все кандидаты 2.4 забиты → «везде шумно» для 2.4
	var busy []wifiBss
	for i := 0; i < 3; i++ {
		busy = append(busy, wifiBss{SSID: "x", Channel: 1, SignalPct: 90, Band: "2.4"})
		busy = append(busy, wifiBss{SSID: "y", Channel: 6, SignalPct: 90, Band: "2.4"})
		busy = append(busy, wifiBss{SSID: "z", Channel: 11, SignalPct: 90, Band: "2.4"})
	}
	_, recs, _ = analyzeWifi(nil, busy, nil)
	r, ok := hasRec(recs, "wf_allbusy")
	if !ok || r.Sev != 2 {
		t.Fatalf("analyzeWifi(всё занято) = %v, хочу wf_allbusy", recCodes(recs))
	}

	// эфир пуст → «вокруг никого»
	_, recs, _ = analyzeWifi(nil, nil, nil)
	if len(recs) != 1 || recs[0].Code != "wf_empty" {
		t.Errorf("analyzeWifi(пусто) = %v, хочу wf_empty", recCodes(recs))
	}
}

func TestAnalyzeWifiBandsShape(t *testing.T) {
	nets := []wifiBss{
		{SSID: "a", Channel: 6, SignalPct: 60, Band: "2.4"},
		{SSID: "b", Channel: 100, SignalPct: 40, Band: "5"},
	}
	bands, _, _ := analyzeWifi(nil, nets, nil)
	if len(bands) != 2 || bands[0].Band != "2.4" || bands[1].Band != "5" {
		t.Fatalf("bands = %+v, хочу [2.4 5]", bands)
	}
	if len(bands[0].Channels) != 13 || len(bands[1].Channels) != 25 {
		t.Errorf("каналов: %d/%d, хочу 13/25",
			len(bands[0].Channels), len(bands[1].Channels))
	}
	var ch100 wifiChannel
	for _, c := range bands[1].Channels {
		if c.Ch == 100 {
			ch100 = c
		}
	}
	if !ch100.DFS || ch100.Nets != 1 {
		t.Errorf("ch100 = %+v, хочу DFS и 1 сеть", ch100)
	}
}

// ── память рекомендаций: гистерезис, признание переезда, авторежим соседей ──

// wfChurnNets — три сильные сети на заданном канале (типичный «занятый» эфир).
func wfChurnNets(ch int, macPrefix string) []wifiBss {
	var nets []wifiBss
	for i := 0; i < 3; i++ {
		nets = append(nets, wifiBss{
			SSID: macPrefix + string(rune('a'+i)), BSSID: macPrefix + string(rune('a'+i)),
			Channel: ch, SignalPct: 90, Band: "2.4",
		})
	}
	return nets
}

func TestWifiMoveRequiresReallyBadChannel(t *testing.T) {
	// умеренная загрузка (2 сети на канале, ~47%) при полностью чистом
	// кандидате: раньше wf_move появлялся при зазоре >10 — теперь нужен
	// порог 60%, иначе пользователь гоняет роутер по каналам впустую
	nets := []wifiBss{
		{SSID: "a", BSSID: "aa", Channel: 6, SignalPct: 70, Band: "2.4"},
		{SSID: "b", BSSID: "ab", Channel: 6, SignalPct: 70, Band: "2.4"},
	}
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, recs, _ := analyzeWifi(cur, nets, nil)
	if r, ok := hasRec(recs, "wf_move"); ok {
		t.Errorf("при умеренной загрузке (%d%%) wf_move не нужен, получили %+v", wsLoadPctCur(nets, 6), r)
	}
	if _, ok := hasRec(recs, "wf_keep"); !ok {
		t.Errorf("хочу wf_keep при умеренной загрузке: %v", recCodes(recs))
	}
}

func TestWifiMoveStillFiresWhenReallyBad(t *testing.T) {
	// канал 6 забит тремя сильными сетями → 100%? нет: 3 сети с весом
	// сигнала (0.9^1.5≈0.85) дают load≈2.56 → 100%; кандидат 1 чист → move
	nets := wfChurnNets(6, "p1")
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, recs, mem := analyzeWifi(cur, nets, nil)
	r, ok := hasRec(recs, "wf_move")
	if !ok {
		t.Fatalf("при 100%% на канале хочу wf_move: %v", recCodes(recs))
	}
	if r.argI("ch") != 1 {
		t.Errorf("wf_move ch = %d, хочу 1", r.argI("ch"))
	}
	if mem.recCh != 1 || mem.recBand != "2.4" {
		t.Errorf("память не запомнила рекомендацию: %+v", mem)
	}
}

func TestWifiAckAfterMove(t *testing.T) {
	// скан 1: рекомендация перейти на 1; скан 2: пользователь на канале 1,
	// нагрузка умеренная → wf_onrec (признание), а не новая команда
	nets := wfChurnNets(6, "p1")
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, _, mem := analyzeWifi(cur, nets, nil)

	cur2 := &wifiCur{Connected: true, SSID: "me", Channel: 1, Band: "2.4", SignalPct: 70}
	_, recs, mem2 := analyzeWifi(cur2, nets, &mem)
	r, ok := hasRec(recs, "wf_onrec")
	if !ok {
		t.Fatalf("после переезда хочу wf_onrec: %v", recCodes(recs))
	}
	if r.argI("ch") != 1 {
		t.Errorf("wf_onrec ch = %d, хочу 1", r.argI("ch"))
	}
	if _, ok := hasRec(recs, "wf_move"); ok {
		t.Errorf("wf_move сразу после переезда не нужен: %v", recCodes(recs))
	}
	// память рекомендации сохраняется, пока пользователь на ней
	if mem2.recCh != 1 {
		t.Errorf("память потеряла recCh: %+v", mem2)
	}
}

func TestWifiMoveAgainWhenRecommendedChannelDegrades(t *testing.T) {
	// пользователь на рекомендованном канале 1, но тот сам просел:
	// три сильные сети на 1, канал 6 чист (tie-break по номеру) → снова wf_move
	nets := wfChurnNets(1, "p2")
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 1, Band: "2.4", SignalPct: 70}
	mem := wfRecMem{recCh: 1, recBand: "2.4"}
	_, recs, mem2 := analyzeWifi(cur, nets, &mem)
	r, ok := hasRec(recs, "wf_move")
	if !ok {
		t.Fatalf("при просадке рекомендованного канала хочу wf_move: %v", recCodes(recs))
	}
	if r.argI("ch") != 6 {
		t.Errorf("wf_move ch = %d, хочу 6", r.argI("ch"))
	}
	if mem2.recCh != 6 {
		t.Errorf("память должна указывать на канал 6: %+v", mem2)
	}
}

func TestWifiChurnNeighborsBlockMove(t *testing.T) {
	// канал 6 забит, кандидат 1 тише, НО две знакомые сети сменили канал
	// с прошлого скана (авторежим соседей) → wf_churn вместо wf_move
	prev := wfRecMem{havePrev: true, prevBest: 1, prevNets: map[string]int{
		"aa": 3, "ab": 8, "ac": 6, // ac остался на 6 (наш канал), aa и ab ушли
	}}
	nets := append(wfChurnNets(6, "p1"), wifiBss{
		SSID: "aa", BSSID: "aa", Channel: 5, SignalPct: 85, Band: "2.4",
	}, wifiBss{
		SSID: "ab", BSSID: "ab", Channel: 9, SignalPct: 85, Band: "2.4",
	}, wifiBss{
		SSID: "ac", BSSID: "ac", Channel: 6, SignalPct: 85, Band: "2.4", // остался — виден в обоих сканах
	})
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, recs, _ := analyzeWifi(cur, nets, &prev)
	if _, ok := hasRec(recs, "wf_move"); ok {
		t.Errorf("при авторежиме соседей wf_move не нужен: %v", recCodes(recs))
	}
	if _, ok := hasRec(recs, "wf_churn"); !ok {
		t.Errorf("хочу честную wf_churn при скачущих соседях: %v", recCodes(recs))
	}
}

func TestWifiUnstableWinnerBlocksMove(t *testing.T) {
	// канал плохой, но лучший канал меняется между сканами (1 → 11):
	// переезд откладывается — wf_churn
	nets := wfChurnNets(6, "p1")
	nets = append(nets, wifiBss{SSID: "z", BSSID: "zz", Channel: 1, SignalPct: 95, Band: "2.4"})
	cur := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, _, mem := analyzeWifi(cur, nets, nil) // прошёл скан, best=11

	// второй скан: сеть z ушла с 1 на 11 → теперь лучшим стал другой канал
	nets2 := wfChurnNets(6, "p1")
	nets2 = append(nets2, wifiBss{SSID: "z", BSSID: "zz", Channel: 11, SignalPct: 95, Band: "2.4"})
	cur2 := &wifiCur{Connected: true, SSID: "me", Channel: 6, Band: "2.4", SignalPct: 70}
	_, recs, _ := analyzeWifi(cur2, nets2, &mem)
	if _, ok := hasRec(recs, "wf_move"); ok {
		t.Errorf("при скачущем победителе wf_move не нужен: %v", recCodes(recs))
	}
	if _, ok := hasRec(recs, "wf_churn"); !ok {
		t.Errorf("хочу wf_churn при нестабильном победителе: %v", recCodes(recs))
	}
}

// wsLoadPctCur — загрузка канала в процентах (для сообщений об ошибках).
func wsLoadPctCur(nets []wifiBss, ch int) int {
	l, _ := wsLoadAt("2.4", ch, nets)
	return wsLoadPct(l)
}
