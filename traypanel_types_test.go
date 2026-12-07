package main

// Тесты протокола панели трея: страница (tray.html) → хост (tpParseMsg +
// trayPanelDispatch), белые списки значений, единый статус и полнота
// локали страницы.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// tpRecorder — колбэки панели, которые запоминают последний вызов.
type tpRecorder struct{ got []string }

func (r *tpRecorder) actions() trayPanelActions {
	add := func(s string) { r.got = append(r.got, s) }
	return trayPanelActions{
		onRun:       func() { add("run") },
		onDash:      func() { add("dash") },
		onQuit:      func() { add("quit") },
		onInterval:  func(v int) { add("interval=" + itoa(v)) },
		onDL:        func(v int) { add("dl=" + itoa(v)) },
		onUL:        func(v int) { add("ul=" + itoa(v)) },
		onBad:       func(v float64) { add("bad=" + tpTrim1(v)) },
		onGood:      func(v float64) { add("good=" + tpTrim1(v)) },
		onNotif:     func(s string) { add("notif=" + s) },
		onLang:      func(s string) { add("lang=" + s) },
		onAutoStart: func(b bool) { add("autostart=" + btoa(b)) },
		onAutoUpd:   func(b bool) { add("autoupd=" + btoa(b)) },
		onStyle:     func(b bool) { add("style=" + btoa(b)) },
		onProv:      func(s string) { add("prov=" + s) },
	}
}

func itoa(v int) string { b, _ := json.Marshal(v); return string(b) }
func btoa(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// TestTrayProtocolAccepts — дословно те JSON-строки, что шлёт send() из
// tray.html, доходят до нужных колбэков с верными значениями.
func TestTrayProtocolAccepts(t *testing.T) {
	cases := []struct{ raw, want string }{
		{`{"act":"run"}`, "run"},
		{`{"act":"dash"}`, "dash"},
		{`{"act":"interval","v":10}`, "interval=10"},
		{`{"act":"interval","v":60}`, "interval=60"},
		{`{"act":"dl","v":50}`, "dl=50"},
		{`{"act":"ul","v":2}`, "ul=2"},
		{`{"act":"bad","v":15}`, "bad=15"},
		{`{"act":"good","v":250}`, "good=250"},
		{`{"act":"notif","s":"problems"}`, "notif=problems"},
		{`{"act":"lang","s":"en"}`, "lang=en"},
		{`{"act":"autostart","b":true}`, "autostart=true"},
		{`{"act":"autoupd","b":false}`, "autoupd=false"},
		{`{"act":"style","b":true}`, "style=true"},
		{`{"act":"prov","s":"mlab"}`, "prov=mlab"},
		{`{"act":"prov","s":"librespeed"}`, "prov=librespeed"},
		{`{"act":"prov","s":"cloudflare"}`, "prov=cloudflare"},
	}
	for _, c := range cases {
		rec := &tpRecorder{}
		trayPanelSetActions(rec.actions())
		m, err := tpParseMsg(c.raw)
		if err != nil {
			t.Fatalf("%s: разбор: %v", c.raw, err)
		}
		if !trayPanelDispatch(m) {
			t.Errorf("%s: отклонено", c.raw)
			continue
		}
		if len(rec.got) != 1 || rec.got[0] != c.want {
			t.Errorf("%s: вызвано %v, хочу [%s]", c.raw, rec.got, c.want)
		}
	}
	trayPanelSetActions(trayPanelActions{})
}

// TestTrayProtocolRejects — значения вне списков выбора и старый формат
// страницы ({act, v:"строка"}) не меняют настройки.
func TestTrayProtocolRejects(t *testing.T) {
	bad := []string{
		`{"act":"interval","v":0}`,
		`{"act":"interval","v":-5}`,
		`{"act":"interval","v":7}`,
		`{"act":"interval","v":15.5}`,
		`{"act":"interval","v":1e12}`,
		`{"act":"dl","v":999}`,
		`{"act":"ul","v":3}`,
		`{"act":"bad","v":4}`,
		`{"act":"good","v":0}`,
		`{"act":"notif","s":"loud"}`,
		`{"act":"lang","s":"de"}`,
		`{"act":"prov","s":"ookla"}`,
		`{"act":"prov"}`,
		`{"act":"lang"}`,
		`{"act":"nope"}`,
	}
	rec := &tpRecorder{}
	trayPanelSetActions(rec.actions())
	defer trayPanelSetActions(trayPanelActions{})
	for _, raw := range bad {
		m, err := tpParseMsg(raw)
		if err != nil {
			continue // и так не пройдёт
		}
		if trayPanelDispatch(m) {
			t.Errorf("%s: принято, хочу отказ", raw)
		}
	}
	if len(rec.got) != 0 {
		t.Errorf("колбэки вызваны на недопустимых значениях: %v", rec.got)
	}
	// старый формат страницы ломал разбор целиком — теперь это ошибка
	// разбора, которую хост пишет в журнал, а не молчаливый return
	for _, raw := range []string{`{"act":"lang","v":"en"}`, `{"act":"autostart","v":true}`, `not json`, `{}`} {
		if _, err := tpParseMsg(raw); err == nil {
			t.Errorf("%s: разобрано без ошибки", raw)
		}
	}
}

func TestQualityLevel(t *testing.T) {
	cases := []struct {
		down, ping, loss float64
		lvl, key         string
	}{
		{100, 10, 0, lvlOK, "st_ok"},
		{30, 10, 0, lvlWarn, "st_slow"},   // между bad=10 и good=50
		{5, 10, 0, lvlBad, "st_bad"},      // ниже bad
		{100, 120, 0, lvlWarn, "st_ping"}, // пинг ≥ 100
		{100, 300, 0, lvlBad, "st_ping"},  // пинг ≥ 250
		{100, 10, 2, lvlWarn, "st_loss"},  // потери ≥ 1 %
		{100, 10, 6, lvlBad, "st_loss"},   // потери ≥ 5 %
		{30, 300, 0, lvlBad, "st_ping"},   // худшее — пинг
		{5, 300, 6, lvlBad, "st_bad"},     // при равенстве важнее скорость
		{30, 120, 2, lvlWarn, "st_slow"},  // все warn — причина скорость
		{50, 99.9, 0.99, lvlOK, "st_ok"},  // ровно на границе good — норма
	}
	for _, c := range cases {
		lvl, key := qualityLevel(c.down, c.ping, c.loss, 10, 50)
		if lvl != c.lvl || key != c.key {
			t.Errorf("qualityLevel(%v,%v,%v) = %s/%s, хочу %s/%s",
				c.down, c.ping, c.loss, lvl, key, c.lvl, c.key)
		}
	}
}

func TestPanelStatus(t *testing.T) {
	base := trayPanelData{Has: true, Down: 100, Ping: 10, Bad: 10, Good: 50, TS: "14:32:05"}
	cases := []struct {
		name string
		mod  func(d *trayPanelData)
		lvl  string
		ts   string
	}{
		{"норма", func(d *trayPanelData) {}, "ok", "14:32"},
		{"идёт проверка", func(d *trayPanelData) { d.Checking = true; d.Err = "x" }, "checking", ""},
		{"ошибка поверх старого замера", func(d *trayPanelData) { d.Err = "timeout"; d.ErrTS = "15:00" }, "offline", "15:00"},
		{"нет данных", func(d *trayPanelData) { d.Has = false }, "idle", ""},
		{"плохо", func(d *trayPanelData) { d.Down = 3 }, "bad", "14:32"},
	}
	for _, c := range cases {
		d := base
		c.mod(&d)
		st := panelStatus(d)
		if st.Level != c.lvl || st.TS != c.ts {
			t.Errorf("%s: %+v, хочу level=%s ts=%s", c.name, st, c.lvl, c.ts)
		}
	}
}

// TestTrayPageStringKeys — каждый ключ, который рисует встроенная
// tray.html (data-t, статусы, фазы), есть в tpStringKeys, а каждый ключ
// tpStringKeys есть в таблице i18n на обоих языках.
func TestTrayPageStringKeys(t *testing.T) {
	page := string(trayHTML)
	need := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-t="([a-z_]+)"`).FindAllStringSubmatch(page, -1) {
		need[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`\btr\('([a-z_]+)'\)`).FindAllStringSubmatch(page, -1) {
		need[m[1]] = true
	}
	// динамические: фазы проверки и ключи статуса из Go
	for _, ph := range []string{"meta", "ping", "download", "upload", "loss"} {
		need["ph_"+ph] = true
	}
	for _, k := range []string{"checking", "st_err", "st_idle", "st_ok", "st_slow", "st_bad", "st_ping", "st_loss"} {
		need[k] = true
	}
	for _, k := range []string{"today", "month", "now"} { // строки трафика (buildTraffic)
		need[k] = true
	}
	if len(need) < 30 {
		t.Fatalf("нашлось всего %d ключей — регэкспы не совпадают со страницей", len(need))
	}
	for k := range need {
		if _, ok := tpStringKeys[k]; !ok {
			t.Errorf("страница рисует %q, но его нет в tpStringKeys", k)
		}
	}
	for k, key := range tpStringKeys {
		e, ok := i18nTable[key]
		if !ok {
			t.Errorf("tpStringKeys[%q] = %q: нет в i18nTable", k, key)
			continue
		}
		if strings.TrimSpace(e[0]) == "" || strings.TrimSpace(e[1]) == "" {
			t.Errorf("ключ %q: пустой перевод", key)
		}
	}
}

// TestTrayPayloadShape — снимок содержит поля, которые читает страница,
// а интервал по умолчанию (10 мин) — среди сегментов.
func TestTrayPayloadShape(t *testing.T) {
	d := trayPanelData{Has: true, Down: 61.9, Ping: 120, Loss: 0, Bad: 10, Good: 50,
		Interval: defaultConfig().IntervalMin, DayDown: 3 << 30, Series: []tpGraphPt{{Down: 1, Up: 2}}}
	var p map[string]any
	if err := json.Unmarshal(trayPanelPayloadJSON(d), &p); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"has", "checking", "phase", "frac", "status", "down", "up", "ping",
		"jitter", "loss", "pingLvl", "lossLvl", "ip", "net", "server", "ts", "nowDown", "nowUp",
		"dayDown", "dayUp", "monDown", "monUp", "interval", "bad", "good", "dl", "ul", "notif",
		"lang", "autostart", "autoupd", "graph", "series", "version", "strings", "segs", "prov", "provHint"} {
		if _, ok := p[k]; !ok {
			t.Errorf("в снимке нет поля %q", k)
		}
	}
	if s, _ := p["dayDown"].(string); !strings.Contains(s, "3") {
		t.Errorf("dayDown = %v, хочу отформатированную строку", p["dayDown"])
	}
	if p["pingLvl"] != "warn" {
		t.Errorf("pingLvl = %v, хочу warn для 120 мс", p["pingLvl"])
	}
	_, vals := tpIntervalSegs(defaultConfig().IntervalMin)
	if !slices.Contains(vals, defaultConfig().IntervalMin) {
		t.Errorf("интервал по умолчанию %d не среди сегментов %v", defaultConfig().IntervalMin, vals)
	}
	if _, vals := tpIntervalSegs(20); !slices.Contains(vals, 20) || !slices.IsSorted(vals) {
		t.Errorf("значение не из списка должно добавляться по порядку: %v", vals)
	}
}
