package main

// Анализатор Wi-Fi: карта загруженности каналов 2.4/5 ГГц и рекомендация,
// на какой канал переставить роутер. Один скан за раз: триггер обновления
// списка сетей (wlanapi, где есть) → «netsh wlan show interfaces» и
// «netsh wlan show networks mode=bssid» → оценка каналов → правила.
// Нагрузка канала = Σ «громкость соседей × их перекрытие с каналом»:
// на 2.4 ГГц даже соседние каналы мешают (не пересекаются только 1/6/11),
// на 5 ГГц мешает в основном совпадение канала. Чистые функции (парсеры,
// веса, рекомендация) — здесь и в тестах; добыча данных — wifiscan_*.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	wsIdle    = "idle"
	wsRunning = "running"
	wsDone    = "done"
	wsError   = "error"
)

// каналы для карты и рекомендаций
var (
	wsBand24 = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}
	wsBand5  = []int{
		36, 40, 44, 48, 52, 56, 60, 64,
		100, 104, 108, 112, 116, 120, 124, 128, 132, 136, 140, 144,
		149, 153, 157, 161, 165,
	}
	// DFS — радарные каналы 5 ГГц: роутер обязан их покидать при радаре,
	// поэтому в рекомендации не предлагаем
	wsDFS = map[int]bool{
		52: true, 56: true, 60: true, 64: true,
		100: true, 104: true, 108: true, 112: true, 116: true,
		120: true, 124: true, 128: true, 132: true, 136: true, 140: true, 144: true,
	}
	wsCandidates24 = []int{1, 6, 11}
	wsCandidates5  = []int{36, 40, 44, 48, 149, 153, 157, 161, 165}
)

// задержка после триггера: адаптер успевает пройтись по каналам
const wsSettle = 3500 * time.Millisecond

// нагрузка «в точке 100%»: ≈2–3 сильные сети на одном канале
const wsLoadRef = 2.5

// wifiBss — одна точка доступа из скана (включая свою).
type wifiBss struct {
	SSID      string
	BSSID     string
	Channel   int
	SignalPct int
	Band      string // "2.4" | "5" | "6"
}

// wifiCur — текущее подключение (не Wi-Fi / не подключены — nil).
type wifiCur struct {
	Connected bool
	SSID      string
	Channel   int
	Band      string
	SignalPct int
}

// wifiCurOut — текущее подключение для /api/wifi.
type wifiCurOut struct {
	Connected bool   `json:"connected"`
	SSID      string `json:"ssid,omitempty"`
	Ch        int    `json:"ch,omitempty"`
	Band      string `json:"band,omitempty"`
	Pct       int    `json:"pct,omitempty"`
}

// wifiChannel — нагрузка одного канала для карты.
type wifiChannel struct {
	Ch   int  `json:"ch"`
	Load int  `json:"load"` // 0..100
	Nets int  `json:"nets"` // сетей прямо на канале
	DFS  bool `json:"dfs,omitempty"`
}

// wifiBandOut — блок одной полосы для /api/wifi.
type wifiBandOut struct {
	Band     string        `json:"band"`
	Channels []wifiChannel `json:"channels"`
}

// wifiState — снимок для /api/wifi.
type wifiState struct {
	State     string        `json:"state"`
	Err       string        `json:"err,omitempty"`
	Available bool          `json:"available"`          // Wi-Fi-адаптер найден
	Blocked   string        `json:"blocked,omitempty"` // "location" — Windows требует службы определения местоположения
	ElapsedMs int64         `json:"elapsedMs"`
	NetsTotal int           `json:"netsTotal,omitempty"`
	Cur       *wifiCurOut   `json:"cur,omitempty"`
	Bands     []wifiBandOut `json:"bands,omitempty"`
	Recs      []ndRec       `json:"recs,omitempty"`
	LastRun   string        `json:"lastRun,omitempty"`
}

// WifiScan — контроллер сканера; снимок отдаётся под мьютексом.
type WifiScan struct {
	mu      sync.Mutex
	state   string
	err     string
	started time.Time
	durMs   int64
	lastRun time.Time
	avail   bool
	blocked string // "location" — Windows прячет Wi-Fi-список без служб расположения
	cur     *wifiCur
	nets    []wifiBss
	bands   []wifiBandOut
	recs    []ndRec
	recMem  wfRecMem // память рекомендаций: гистерезис против «переключайся туда-сюда»
}

// wfRecMem — память рекомендаций между сканами. Без неё лучший канал
// скачет от шума RSSI, и пользователь получает бесконечное «переключитесь
// на канал N» при каждом скане.
type wfRecMem struct {
	recCh    int            // канал последней рекомендации wf_move (0 — не было)
	recBand  string
	prevBest int            // лучший канал прошлого скана (устойчивость победителя)
	havePrev bool
	prevNets map[string]int // BSSID → канал прошлого скана (детект авторежима соседей)
}

// NewWifiScan создаёт сканер в состоянии idle.
func NewWifiScan() *WifiScan { return &WifiScan{state: wsIdle} }

// Running — идёт ли скан прямо сейчас.
func (w *WifiScan) Running() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state == wsRunning
}

// Start запускает скан в фоне; ошибки — локализованные тексты (HTTP 409).
func (w *WifiScan) Start() error {
	w.mu.Lock()
	defer w.mu.Unlock() // единственный Unlock: двойной разлок — фатальная
	// ошибка «unlock of unlocked mutex», убивающая процесс (v1.8.0–v1.8.2)
	if w.state == wsRunning {
		return fmt.Errorf("%s", T("ws_err_running"))
	}
	w.state = wsRunning
	w.started = time.Now()
	w.durMs = 0
	w.err = ""

	// run() берёт мьютекс только после паузы settle — к тому моменту
	// Start уже вернётся и defer успеет разлочить
	go w.run()
	return nil
}

// Snapshot — копия состояния для /api/wifi.
func (w *WifiScan) Snapshot() wifiState {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := wifiState{
		State:     w.state,
		Err:       w.err,
		Available: w.avail,
		Blocked:   w.blocked,
		NetsTotal: len(w.nets),
		Bands:     w.bands,
		Recs:      append([]ndRec(nil), w.recs...),
	}
	if !w.lastRun.IsZero() {
		st.LastRun = w.lastRun.Format(time.RFC3339)
	}
	if w.state == wsRunning {
		st.ElapsedMs = time.Since(w.started).Milliseconds()
	} else {
		st.ElapsedMs = w.durMs
	}
	if w.cur != nil {
		st.Cur = &wifiCurOut{
			Connected: w.cur.Connected, SSID: w.cur.SSID,
			Ch: w.cur.Channel, Band: w.cur.Band, Pct: w.cur.SignalPct,
		}
	}
	return st
}

// errWifiAccessDenied — wlanapi отвечает ERROR_ACCESS_DENIED (5), когда
// Windows прячет Wi-Fi-данные без служб определения местоположения.
var errWifiAccessDenied = errors.New("wlanapi: access denied")

// run — сам скан: триггер → пауза → BSS-список (биндинги wlanapi; запасной
// источник — netsh) → оценка.
func (w *WifiScan) run() {
	defer func() {
		if r := recover(); r != nil {
			w.finish(wsError, fmt.Sprintf("wifiscan: panic: %v", r))
		}
	}()
	wifiTriggerScan() // попросить адаптер обновить список (best effort)
	time.Sleep(wsSettle)

	var nets []wifiBss
	var cur *wifiCur
	var avail bool
	var blocked string

	nets, cur, err := wifiAcquireNative()
	switch {
	case err == nil:
		avail = true
	case errors.Is(err, errWifiAccessDenied):
		// адаптер есть, но Windows прячет данные без служб местоположения
		avail, blocked = true, "location"
	default:
		// запасной источник — текстовый netsh (не-Windows, нет адаптера…)
		ifaceOut := wifiInterfacesOut()
		netsOut := wifiNetworksOut()
		if wsLocationBlocked(ifaceOut) || wsLocationBlocked(netsOut) {
			blocked = "location"
		}
		avail = ifaceOut != "" || netsOut != ""
		if c, ok := parseWifiIface(ifaceOut); ok {
			cur = &c
		}
		nets = parseWifiNetworks(netsOut)
	}

	w.mu.Lock()
	w.avail, w.blocked = avail, blocked
	w.cur, w.nets = cur, nets
	w.mu.Unlock()

	bands, recs, mem := analyzeWifi(cur, nets, &w.recMem)
	w.mu.Lock()
	w.bands, w.recs, w.recMem = bands, recs, mem
	w.mu.Unlock()
	w.finish(wsDone, "")
}

// finish фиксирует итог скана.
func (w *WifiScan) finish(state, errMsg string) {
	w.mu.Lock()
	w.state = state
	w.err = errMsg
	w.durMs = time.Since(w.started).Milliseconds()
	w.lastRun = time.Now()
	w.mu.Unlock()
}

// ── оценка каналов (чистые функции) ─────────────────────────────────

// classifyBand — полоса по номеру канала; "" — номер не похож на канал.
// 6 ГГц (каналы 1..233) по номеру неотличим от 2.4 — в РФ-эфирах он пока
// не встречается, а при появлении попадёт в полосу 2.4 (см. тест).
func classifyBand(ch int) string {
	switch {
	case ch >= 1 && ch <= 14:
		return "2.4"
	case ch >= 32 && ch <= 177:
		return "5"
	case ch >= 178 && ch <= 233:
		return "6"
	}
	return ""
}

// wsOverlapW24 — сколько «мешает» сеть в d каналах на 2.4 ГГц
// (широкие «плечи»: соседние каналы заметно перекрываются).
func wsOverlapW24(d int) float64 {
	switch {
	case d == 0:
		return 1
	case d == 1:
		return 0.7
	case d == 2:
		return 0.45
	case d == 3:
		return 0.25
	case d == 4:
		return 0.1
	}
	return 0
}

// wsOverlapW5 — то же на 5 ГГц: мешает в основном совпадение канала,
// плюс небольшой вклад рядом стоящих (40/80 МГц соседи).
func wsOverlapW5(d int) float64 {
	switch {
	case d == 0:
		return 1
	case d <= 2:
		return 0.2
	case d <= 4:
		return 0.1
	}
	return 0
}

// wsSigW — «громкость» сети по её сигналу % (0..1], вогнутая, чтобы
// россыпь слабых сетей не забивала одну сильную.
func wsSigW(pct int) float64 {
	return math.Pow(float64(pct)/100, 1.5)
}

// wsLoadAt — нагрузка канала ch полосы band от списка сетей и число сетей
// прямо на канале.
func wsLoadAt(band string, ch int, nets []wifiBss) (load float64, coNets int) {
	var ov func(int) float64
	if band == "2.4" {
		ov = wsOverlapW24
	} else {
		ov = wsOverlapW5
	}
	for _, n := range nets {
		if n.Band != band {
			continue
		}
		w := ov(abs(n.Channel - ch)) * wsSigW(n.SignalPct)
		if w > 0 {
			load += w
		}
		if n.Channel == ch {
			coNets++
		}
	}
	return load, coNets
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// wsLoadPct — нагрузка в процентах для карты.
func wsLoadPct(load float64) int {
	return int(math.Round(math.Min(load/wsLoadRef, 1) * 100))
}

// wsBestOf — лучший канал из кандидатов: минимум нагрузки, при равенстве —
// меньше сетей на канале, затем меньший номер (детерминированно).
func wsBestOf(band string, cands []int, nets []wifiBss) (ch int, load float64, coNets int) {
	for i, c := range cands {
		l, n := wsLoadAt(band, c, nets)
		if i == 0 || l < load || (l == load && n < coNets) ||
			(l == load && n == coNets && c < ch) {
			ch, load, coNets = c, l, n
		}
	}
	return ch, load, coNets
}

// analyzeWifi — карта каналов по полосам и рекомендации (коды rec_wf_*,
// текст рендерит фронтенд — язык меняется без перезапуска скана).
// mem — память между сканами (nil в тестах): гистерезис и детект авторежима.
func analyzeWifi(cur *wifiCur, nets []wifiBss, mem *wfRecMem) ([]wifiBandOut, []ndRec, wfRecMem) {
	bands := wsBandsMap(nets)
	var recs []ndRec
	var next wfRecMem
	switch {
	case len(nets) == 0:
		recs = append(recs, ndRec{Code: "wf_empty", Sev: 1})
	case cur != nil && cur.Connected && (cur.Band == "2.4" || cur.Band == "5"):
		recs, next = wsRecForCurrent(cur, nets, bands, mem)
	default:
		// не подключены по Wi-Fi — просто лучшие каналы каждой полосы
		recs = append(recs, wsBestRecs(bands, nets)...)
	}
	return bands, recs, next
}

// wsBandRow — блок полосы из карты (не найдена — nil).
func wsBandRow(bands []wifiBandOut, band string) *wifiBandOut {
	for i := range bands {
		if bands[i].Band == band {
			return &bands[i]
		}
	}
	return nil
}

// wsBandsMap — карта каналов: полоса 2.4 — все каналы 1..13, полоса 5 —
// стандартный список (включая DFS), полоса 6 — только найденные каналы.
func wsBandsMap(nets []wifiBss) []wifiBandOut {
	row := func(band string, list []int) wifiBandOut {
		out := wifiBandOut{Band: band, Channels: make([]wifiChannel, 0, len(list))}
		for _, ch := range list {
			l, n := wsLoadAt(band, ch, nets)
			out.Channels = append(out.Channels, wifiChannel{
				Ch: ch, Load: wsLoadPct(l), Nets: n, DFS: wsDFS[ch],
			})
		}
		return out
	}
	out := []wifiBandOut{row("2.4", wsBand24), row("5", wsBand5)}
	var ch6 []int
	seen := map[int]bool{}
	for _, n := range nets {
		if n.Band == "6" && !seen[n.Channel] {
			seen[n.Channel] = true
			ch6 = append(ch6, n.Channel)
		}
	}
	if len(ch6) > 0 {
		sort.Ints(ch6)
		out = append(out, row("6", ch6))
	}
	return out
}

// Пороги переезда: канал должен реально просесть (≥60%), а кандидат —
// быть тише с запасом 20 пунктов карты и стабильно выигрывать между
// сканами. Так «переключись на канал» звучит только когда это имеет смысл,
// а не при каждом дыхании эфира.
const (
	wfMoveCurMin = 60
	wfMoveGap    = 20
)

// wsRecForCurrent — рекомендация для подключённой сети с памятью:
// остаться / переехать / признать переезд / честно сказать про авторежим
// соседей (+ подсказка про 5 ГГц, если та заметно тише).
func wsRecForCurrent(cur *wifiCur, nets []wifiBss, bands []wifiBandOut, mem *wfRecMem) ([]ndRec, wfRecMem) {
	var recs []ndRec

	cands := wsCandidates24
	if cur.Band == "5" {
		cands = wsCandidates5
	}
	bestCh, bestLoad, _ := wsBestOf(cur.Band, cands, nets)
	curLoad, curNets := wsLoadAt(cur.Band, cur.Channel, nets)
	curPct := wsLoadPct(curLoad)
	bestPct := wsLoadPct(bestLoad)

	// память прошлого скана (до обновления)
	var prevBestCh int
	prevBestOK, churny := false, false
	var prevNets map[string]int
	if mem != nil {
		prevBestCh, prevBestOK, prevNets = mem.prevBest, mem.havePrev, mem.prevNets
	}

	// детект «соседи в авторежиме»: знакомые сети сменили канал с прошлого
	// скана — карта эфира меняется сама, и «тихий канал» ненадёжен
	if len(prevNets) > 0 {
		seen, hops := 0, 0
		for _, n := range nets {
			if prevCh, ok := prevNets[n.BSSID]; ok {
				seen++
				if prevCh != n.Channel {
					hops++
				}
			}
		}
		churny = seen >= 3 && hops >= 2
	}

	// память этого скана
	next := wfRecMem{prevBest: bestCh, havePrev: true,
		prevNets: map[string]int{}, recCh: 0, recBand: ""}
	if mem != nil {
		next.recCh, next.recBand = mem.recCh, mem.recBand
	}
	for _, n := range nets {
		if n.BSSID != "" {
			next.prevNets[n.BSSID] = n.Channel
		}
	}

	// переезд оправдан: наш канал плохой, кандидат заметно тише и победа
	// кандидата устойчива (та же в прошлый раз, или это первый скан)
	justMoved := next.recCh != 0 && next.recCh == cur.Channel && next.recBand == cur.Band
	wantMove := curPct >= wfMoveCurMin && bestPct+wfMoveGap < curPct
	stable := !prevBestOK || prevBestCh == bestCh

	moveRec := func(sev int) ndRec {
		return ndRec{Code: "wf_move", Sev: sev, Args: map[string]any{
			"ch": float64(bestCh), "band": cur.Band, "cur": float64(cur.Channel),
			"nets": float64(curNets), "load": float64(curPct),
		}}
	}
	churnRec := func() ndRec {
		return ndRec{Code: "wf_churn", Sev: 1, Args: map[string]any{
			"ch": float64(bestCh), "cur": float64(cur.Channel),
			"band": cur.Band, "load": float64(curPct),
		}}
	}

	switch {
	case justMoved && wantMove && bestCh != cur.Channel && stable && !churny:
		// рекомендованный канал сам просел — теперь ок и сменить его
		sev := 2
		if curPct >= 80 {
			sev = 3
		}
		recs = append(recs, moveRec(sev))
		next.recCh, next.recBand = bestCh, cur.Band
	case justMoved:
		// пользователь выполнил рекомендацию — признаём, не дёргаем
		recs = append(recs, ndRec{Code: "wf_onrec", Sev: 1, Args: map[string]any{
			"ch": float64(cur.Channel), "band": cur.Band, "load": float64(curPct),
		}})
	case wantMove && churny, wantMove && prevBestOK && prevBestCh != bestCh:
		// канал плохой, но эфир «живой»: авторежим соседей или победитель
		// скачет — честно объясняем вместо бесконечных переездов
		recs = append(recs, churnRec())
	case wantMove:
		sev := 2
		if curPct >= 80 {
			sev = 3
		}
		recs = append(recs, moveRec(sev))
		next.recCh, next.recBand = bestCh, cur.Band
	default:
		recs = append(recs, ndRec{Code: "wf_keep", Sev: 1, Args: map[string]any{
			"ch": float64(cur.Channel), "band": cur.Band,
		}})
	}

	// 5 ГГц свободнее: подсказываем при подключении к 2.4
	if cur.Band == "2.4" && wsBandRow(bands, "5") != nil {
		b5ch, b5load, _ := wsBestOf("5", wsCandidates5, nets)
		if wsLoadPct(b5load)+15 < wsLoadPct(bestLoad) {
			recs = append(recs, ndRec{Code: "wf_band5", Sev: 1, Args: map[string]any{
				"ch": float64(b5ch),
			}})
		}
	}
	return recs, next
}

// wsBestRecs — не подключены по Wi-Fi: лучший канал каждой полосы,
// с оговоркой «везде шумно», если даже лучший сильно загружен.
func wsBestRecs(bands []wifiBandOut, nets []wifiBss) []ndRec {
	recs := []ndRec(nil)
	for _, b := range bands {
		if b.Band != "2.4" && b.Band != "5" {
			continue
		}
		cands := wsCandidates24
		if b.Band == "5" {
			cands = wsCandidates5
		}
		ch, load, _ := wsBestOf(b.Band, cands, nets)
		if wsLoadPct(load) >= 50 {
			recs = append(recs, ndRec{Code: "wf_allbusy", Sev: 2, Args: map[string]any{
				"ch": float64(ch), "band": b.Band,
			}})
		} else {
			recs = append(recs, ndRec{Code: "wf_best", Sev: 1, Args: map[string]any{
				"ch": float64(ch), "band": b.Band,
			}})
		}
	}
	return recs
}

// ── разбор вывода netsh (чистые функции, тестируются) ───────────────

// wsLocationBlocked — netsh сообщила про запрет на Wi-Fi-данные без
// служб определения местоположения (URI настроек одинаков во всех локалях).
func wsLocationBlocked(out string) bool {
	return strings.Contains(out, "ms-settings:privacy-location")
}

// wifiFreqToCh — центральная частота канала в кГц → полоса и номер канала;
// "" и 0 — частота вне известных диапазонов. 2.4: f = 2412 + 5·(ch−1) плюс
// отдельный японский ch14 (2484 МГц, вне 5-МГц решётки); 5 ГГц:
// f = 5180 + 5·(ch−36); 6 ГГц: f = 5955 + 5·(ch−1).
func wifiFreqToCh(khz uint32) (string, int) {
	switch {
	case khz == 2484000:
		return "2.4", 14
	case khz >= 2412000 && khz <= 2472000:
		return "2.4", int((khz-2412000)/5000) + 1
	case khz >= 5160000 && khz <= 5885000:
		return "5", int((khz-5180000+2500)/5000) + 36
	case khz >= 5955000 && khz <= 7115000:
		return "6", int((khz-5955000)/5000) + 1
	}
	return "", 0
}

// wifiDbmToPct — dBm → качество сигнала %, стандартная шкала Windows
// (−100 dBm → 0 %, −50 dBm и сильнее → 100 %).
func wifiDbmToPct(dbm int32) int {
	switch {
	case dbm >= -50:
		return 100
	case dbm <= -100:
		return 0
	}
	return int(2 * (dbm + 100))
}

// wsLine — «ключ : значение» из строки netsh; значение может быть пустым
// (скрытая сеть печатает «SSID 1 :» без имени).
func wsLine(ln string) (key, val string, ok bool) {
	idx := strings.Index(ln, ":")
	if idx < 0 {
		return "", "", false
	}
	key = strings.ToLower(strings.TrimSpace(ln[:idx]))
	val = strings.TrimSpace(ln[idx+1:])
	return key, val, key != ""
}

// wsIsMAC — значение похоже на MAC-адрес (aa:bb:cc:dd:ee:ff).
func wsIsMAC(s string) bool {
	if strings.Count(s, ":") != 5 || len(s) != 17 {
		return false
	}
	for i, r := range s {
		if i%3 == 2 {
			if s[i] != ':' {
				return false
			}
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// wsFirstInt — первое целое из значения («6», «80%», «2437 МГц»).
func wsFirstInt(v string) int {
	f := strings.Fields(v)
	if len(f) == 0 {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSuffix(f[0], "%"))
	if err != nil {
		return 0
	}
	return n
}

// parseWifiNetworks — «netsh wlan show networks mode=bssid» (локали ru/en):
// список видимых точек доступа. SSID/BSSID-строки узнаются по ключу с
// номером, MAC и названию полосы они не зависят от локали.
func parseWifiNetworks(out string) []wifiBss {
	var nets []wifiBss
	ssid := ""
	var cur *wifiBss
	flush := func() {
		if cur != nil && cur.Channel > 0 {
			cur.Band = classifyBand(cur.Channel)
			if cur.Band != "" {
				nets = append(nets, *cur)
			}
		}
		cur = nil
	}
	for _, ln := range strings.Split(out, "\n") {
		k, v, has := wsLine(ln)
		if !has {
			continue
		}
		switch {
		case strings.HasPrefix(k, "ssid") && k != "ssid": // «SSID 1 : имя»
			flush()
			ssid = v
		case strings.HasPrefix(k, "bssid") && wsIsMAC(v): // «BSSID 1 : mac»
			flush()
			cur = &wifiBss{SSID: ssid, BSSID: strings.ToLower(v)}
		default:
			if cur == nil {
				continue
			}
			switch k {
			case "signal", "сигнал":
				cur.SignalPct = wsFirstInt(v)
			case "channel", "канал":
				cur.Channel = wsFirstInt(v)
			}
		}
	}
	flush()
	return nets
}

// wifiCurParse — разобранная строка интерфейса.
type wifiCurParse struct {
	ssid string
	pct  int
	ch   int
	ok   bool
}

// parseWifiIface — «netsh wlan show interfaces» (локали ru/en): текущая
// сеть, сигнал и канал первого подключённого интерфейса.
func parseWifiIface(out string) (wifiCur, bool) {
	var p wifiCurParse
	for _, ln := range strings.Split(out, "\n") {
		k, v, has := wsLine(ln)
		if !has {
			continue
		}
		switch k {
		case "name", "имя": // начало следующего интерфейса — сброс
			p = wifiCurParse{}
		case "state", "состояние":
			// «disconnected» содержит «connected», поэтому — точные совпадения
			p.ok = v == "connected" || v == "подключен" || v == "подключено"
			if !p.ok {
				p.ssid, p.pct, p.ch = "", 0, 0
			}
		case "ssid":
			if p.ok && p.ssid == "" {
				p.ssid = v
			}
		case "signal", "сигнал":
			if p.ok {
				p.pct = wsFirstInt(v)
			}
		case "channel", "канал":
			if p.ok {
				p.ch = wsFirstInt(v)
			}
		}
	}
	if !p.ok || p.ssid == "" {
		return wifiCur{}, false
	}
	return wifiCur{
		Connected: true, SSID: p.ssid, Channel: p.ch,
		Band: classifyBand(p.ch), SignalPct: p.pct,
	}, true
}

// ── HTTP: /api/wifi, /api/wifi/scan ─────────────────────────────────

// SetWifi подключает сканер (вызывается один раз при старте).
func (d *Dashboard) SetWifi(w *WifiScan) {
	d.mu.Lock()
	d.wifi = w
	d.mu.Unlock()
}

func (d *Dashboard) serveWifi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, T("err_get_only"), http.StatusMethodNotAllowed)
		return
	}
	d.mu.Lock()
	ws := d.wifi
	d.mu.Unlock()
	if ws == nil {
		http.Error(w, T("err_unavailable"), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(ws.Snapshot())
}

func (d *Dashboard) serveWifiScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, T("err_post_only"), http.StatusMethodNotAllowed)
		return
	}
	d.mu.Lock()
	ws := d.wifi
	d.mu.Unlock()
	if ws == nil {
		http.Error(w, T("err_unavailable"), http.StatusServiceUnavailable)
		return
	}
	if err := ws.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── вызовы netsh (Windows; нет netsh/Wi-Fi — пусто) ─────────────────

// wsNetshOut — вывод netsh с таймаутом, перекодированный в UTF-8.
// Используется и анализатором сети (ndNetshWlanOut). Текст нужен даже при
// ненулевом коде выхода: «службы расположения выключены» netsh печатает
// в stdout и завершается с ошибкой.
func wsNetshOut(timeout time.Duration, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "netsh", args...)
	cmd.SysProcAttr = hideConsoleSysProcAttr()
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	return netshDecode(out)
}

func wifiInterfacesOut() string { return wsNetshOut(5*time.Second, "wlan", "show", "interfaces") }
func wifiNetworksOut() string {
	return wsNetshOut(8*time.Second, "wlan", "show", "networks", "mode=bssid")
}

// serveWifiFixLocation открывает настройки расположения Windows (туда
// ведёт подсказка на карточке, когда Wi-Fi-данные спрятаны за службой
// определения местоположения).
func (d *Dashboard) serveWifiFixLocation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, T("err_post_only"), http.StatusMethodNotAllowed)
		return
	}
	wifiOpenLocationSettings() // best effort; нет — на других ОС
	w.WriteHeader(http.StatusNoContent)
}
