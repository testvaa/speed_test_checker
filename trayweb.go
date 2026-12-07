package main

// trayweb.go — веб-слой панели трея (WebView2): страница tray.html и
// JSON-состояние /api/tray/state. Слой кроссплатформенный: на linux/macOS
// эндпоинт просто отдаёт данные (окна панели там нет).

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"
)

//go:embed tray.html
var trayHTML []byte

// serveTrayPage отдаёт страницу панели; WebView2 грузит её с того же
// origin, что и API, поэтому fetch('/api/tray/state') без CORS.
func serveTrayPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(trayHTML)
}

func serveTrayState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(trayPanelStateJSON())
}

// tpTrim1 — «61.9», но «62» вместо «62.0».
func tpTrim1(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if len(s) > 2 && s[len(s)-2:] == ".0" {
		return s[:len(s)-2]
	}
	return s
}

// tpSegs — подписи и значения сегментов настроек (единый список на страницу).
type tpSegs struct {
	Int       []string  `json:"int"`
	IntVals   []int     `json:"intVals"`
	DL        []string  `json:"dl"`
	DLVals    []int     `json:"dlVals"`
	UL        []string  `json:"ul"`
	ULVals    []int     `json:"ulVals"`
	Bad       []string  `json:"bad"`
	BadVals   []float64 `json:"badVals"`
	Good      []string  `json:"good"`
	GoodVals  []float64 `json:"goodVals"`
	Notif     []string  `json:"notif"`
	NotifVals []string  `json:"notifVals"`
	Prov      []string  `json:"prov"`
	ProvVals  []string  `json:"provVals"`
	Lang      []string  `json:"lang"`
	LangVals  []string  `json:"langVals"`
	Style     []string  `json:"style"`
}

// tpLabels / tpLabelsF — подписи сегментов из числовых списков выбора.
func tpLabels(v []int) []string {
	out := make([]string, len(v))
	for i, x := range v {
		out[i] = strconv.Itoa(x)
	}
	return out
}

func tpLabelsF(v []float64) []string {
	out := make([]string, len(v))
	for i, x := range v {
		out[i] = tpTrim1(x)
	}
	return out
}

// tpIntervalSegs — сегменты интервала: те же значения, что в меню трея
// (intervalChoices). Значение не из списка (задано агентом или вручную в
// config.json) добавляется отдельным сегментом, чтобы выбор был виден.
func tpIntervalSegs(cur int) ([]string, []int) {
	vals := slices.Clone(intervalChoices)
	if cur > 0 && !slices.Contains(vals, cur) {
		vals = append(vals, cur)
		slices.Sort(vals)
	}
	labels := make([]string, len(vals))
	for i, m := range vals {
		if m >= 60 && m%60 == 0 {
			labels[i] = T("trayp_hour", m/60)
		} else {
			labels[i] = T("trayp_min", m)
		}
	}
	return labels, vals
}

// trayPanelPayload — JSON-снимок для /api/tray/state и для пуша в страницу
// через window.__tpState (Eval). Форматированные подписи собирает сервер —
// страница остаётся глупым рендером.
type trayPanelPayload struct {
	Has       bool              `json:"has"`
	Checking  bool              `json:"checking"`
	Phase     string            `json:"phase"`
	Frac      float64           `json:"frac"`
	Status    tpStatus          `json:"status"`
	Down      float64           `json:"down"`
	Up        float64           `json:"up"`
	Ping      float64           `json:"ping"`
	Jitter    float64           `json:"jitter"`
	Loss      float64           `json:"loss"`
	PingLvl   string            `json:"pingLvl"` // ""/warn/bad — подсветка строки
	LossLvl   string            `json:"lossLvl"`
	IP        string            `json:"ip"`
	Net       string            `json:"net"`
	Server    string            `json:"server"`
	TS        string            `json:"ts"`
	NowDown   float64           `json:"nowDown"`
	NowUp     float64           `json:"nowUp"`
	DayDown   string            `json:"dayDown"` // «2.10 ГБ» — уже отформатировано
	DayUp     string            `json:"dayUp"`
	MonDown   string            `json:"monDown"`
	MonUp     string            `json:"monUp"`
	Interval  int               `json:"interval"`
	Bad       float64           `json:"bad"`
	Good      float64           `json:"good"`
	DL        int               `json:"dl"`
	UL        int               `json:"ul"`
	Notif     string            `json:"notif"`
	Prov      string            `json:"prov"`
	ProvHint  string            `json:"provHint"` // пометка о выбранном сервисе
	Lang      string            `json:"lang"`
	AutoStart bool              `json:"autostart"`
	AutoUpd   bool              `json:"autoupd"`
	Graph     bool              `json:"graph"`
	Series    [][2]float64      `json:"series"`
	SeriesT   []string          `json:"seriesT"` // время каждой точки графика
	Version   string            `json:"version"`
	Strings   map[string]string `json:"strings"`
	Segs      tpSegs            `json:"segs"`
}

// tpStringKeys — ключи, которые рисует tray.html: имя в странице → ключ
// таблицы i18n. Тест сверяет его с вызовами tr('…') во встроенной странице.
var tpStringKeys = map[string]string{
	"run":           "trayp_run",
	"checking":      "trayp_checking",
	"dash":          "trayp_dash",
	"exit":          "trayp_exit",
	"int_how":       "trayp_int_how",
	"saved_hint":    "trayp_saved_hint",
	"st_ok":         "trayp_ok",
	"st_slow":       "trayp_st_slow",
	"st_bad":        "trayp_st_bad",
	"st_ping":       "trayp_st_ping",
	"st_loss":       "trayp_st_loss",
	"st_err":        "trayp_st_err",
	"st_idle":       "trayp_st_idle",
	"stale":         "trayp_stale",
	"cap_quality":   "trayp_cap_quality",
	"cap_conn":      "trayp_cap_conn",
	"cap_traffic":   "trayp_cap_traffic",
	"cap_general":   "trayp_cap_general",
	"cap_thresh":    "trayp_cap_thresh",
	"cap_behave":    "trayp_cap_behave",
	"ping":          "trayp_ping",
	"jitter":        "trayp_jitter",
	"loss":          "trayp_loss",
	"net":           "trayp_net",
	"server":        "trayp_server",
	"hero_dl":       "trayp_hero_dl",
	"hero_ul":       "trayp_hero_ul",
	"c_ping":        "trayp_c_ping",
	"c_jitter":      "trayp_c_jitter",
	"c_loss":        "trayp_c_loss",
	"g_empty":       "trayp_g_empty",
	"now":           "trayp_now",
	"today":         "trayp_today",
	"month":         "trayp_month",
	"mbps":          "trayp_mbps",
	"ms":            "trayp_ms",
	"ph_meta":       "trayp_ph_meta",
	"ph_ping":       "trayp_ph_ping",
	"ph_download":   "trayp_ph_download",
	"ph_upload":     "trayp_ph_upload",
	"ph_loss":       "trayp_ph_loss",
	"set_title":     "trayp_set_title",
	"set_lang":      "trayp_set_lang",
	"set_style":     "trayp_set_style",
	"set_dl":        "trayp_set_dl",
	"set_ul":        "trayp_set_ul",
	"set_bad":       "trayp_set_bad",
	"set_good":      "trayp_set_good",
	"set_notif":     "trayp_set_notif",
	"set_prov":      "trayp_set_prov",
	"set_autostart": "trayp_set_autostart",
	"set_autoupd":   "trayp_set_autoupd",
}

// tpStrings — локаль страницы на текущем языке.
func tpStrings() map[string]string {
	out := make(map[string]string, len(tpStringKeys))
	for k, key := range tpStringKeys {
		out[k] = T(key)
	}
	return out
}

// tpLvl — подсветка показателя: "", "warn" или "bad".
func tpLvl(v, warn, bad float64) string {
	switch {
	case v >= bad:
		return "bad"
	case v >= warn:
		return "warn"
	}
	return ""
}

// trayPanelStateJSON — снимок панели одним документом (fetch и Eval).
func trayPanelStateJSON() []byte {
	return trayPanelPayloadJSON(trayPanelState())
}

func trayPanelPayloadJSON(d trayPanelData) []byte {
	intL, intV := tpIntervalSegs(d.Interval)
	p := trayPanelPayload{
		Has: d.Has, Checking: d.Checking, Phase: d.Phase, Frac: d.Frac,
		Status: panelStatus(d),
		Down:   d.Down, Up: d.Up, Ping: d.Ping, Jitter: d.Jitter, Loss: d.Loss,
		IP: d.IP, Net: d.Net, Server: d.Server, TS: d.TS,
		NowDown: d.NowDown, NowUp: d.NowUp,
		DayDown: fmtBytes(d.DayDown), DayUp: fmtBytes(d.DayUp),
		MonDown: fmtBytes(d.MonDown), MonUp: fmtBytes(d.MonUp),
		Interval: d.Interval, Bad: d.Bad, Good: d.Good,
		DL: d.DL, UL: d.UL, Notif: d.Notif, Lang: d.Lang,
		Prov: d.Prov, ProvHint: T(providerHintKey(d.Prov)),
		AutoStart: d.AutoStart, AutoUpd: d.AutoUpd, Graph: d.Graph,
		Version: version,
		Strings: tpStrings(),
		Segs: tpSegs{
			Int: intL, IntVals: intV,
			DL: tpLabels(downloadChoices), DLVals: downloadChoices,
			UL: tpLabels(uploadChoices), ULVals: uploadChoices,
			Bad: tpLabelsF(badChoices), BadVals: badChoices,
			Good: tpLabelsF(goodChoices), GoodVals: goodChoices,
			Notif:     []string{T("trayp_notif_all"), T("trayp_notif_prob"), T("trayp_notif_off")},
			NotifVals: []string{"all", "problems", "off"},
			Prov:      provNames(),
			ProvVals:  providerIDs,
			Lang:      []string{"RU", "EN"}, LangVals: []string{LangRu, LangEn},
			Style: []string{T("trayp_style_list"), T("trayp_style_graph")},
		},
		Series: [][2]float64{},
	}
	if d.Has {
		p.PingLvl = tpLvl(d.Ping, pingWarnMs, pingBadMs)
		p.LossLvl = tpLvl(d.Loss, lossWarnPct, lossBadPct)
	}
	today := time.Now().Format("2006-01-02")
	for _, pt := range d.Series {
		p.Series = append(p.Series, [2]float64{pt.Down, pt.Up})
		ts := ""
		if !pt.TS.IsZero() {
			ts = pt.TS.Format("15:04")
			if pt.TS.Format("2006-01-02") != today {
				ts = pt.TS.Format("02.01 15:04")
			}
		}
		p.SeriesT = append(p.SeriesT, ts)
	}
	b, _ := json.Marshal(p)
	return b
}

// provNames — подписи сегментов сервиса замера.
func provNames() []string {
	out := make([]string, len(providerIDs))
	for i, id := range providerIDs {
		out[i] = providerName(id)
	}
	return out
}
