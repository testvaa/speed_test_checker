package main

// LibreSpeed — открытый спидтест (github.com/librespeed/speedtest). Серверы
// держат волонтёры; публичный список — librespeed.org/backend-servers.
// Протокол — простой HTTP: garbage.php?ckSize=N отдаёт N МиБ мусора,
// empty.php принимает POST и отвечает пустым телом (он же — проба пинга),
// getIP.php сообщает IP клиента и, если сервер настроен, провайдера.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const libreListURL = "https://librespeed.org/backend-servers/servers.php"

// lsServer — запись публичного списка серверов.
type lsServer struct {
	ID       int    `json:"id"`
	Name     string `json:"name"` // «Amsterdam, Netherlands (Clouvider)»
	Server   string `json:"server"`
	DlURL    string `json:"dlURL"`
	UlURL    string `json:"ulURL"`
	PingURL  string `json:"pingURL"`
	GetIPURL string `json:"getIpURL"`
	Sponsor  string `json:"sponsorName"`
}

// libreFallback — несколько серверов на случай, если список недоступен.
var libreFallback = []lsServer{
	{ID: 50, Name: "Frankfurt, Germany (Clouvider)", Server: "https://fra.speedtest.clouvider.net/backend", DlURL: "garbage.php", UlURL: "empty.php", PingURL: "empty.php", GetIPURL: "getIP.php", Sponsor: "Clouvider"},
	{ID: 51, Name: "Amsterdam, Netherlands (Clouvider)", Server: "https://ams.speedtest.clouvider.net/backend", DlURL: "garbage.php", UlURL: "empty.php", PingURL: "empty.php", GetIPURL: "getIP.php", Sponsor: "Clouvider"},
	{ID: 49, Name: "London, England (Clouvider)", Server: "https://lon.speedtest.clouvider.net/backend", DlURL: "garbage.php", UlURL: "empty.php", PingURL: "empty.php", GetIPURL: "getIP.php", Sponsor: "Clouvider"},
	{ID: 101, Name: "Helsinki, Finland (Hetzner)", Server: "https://www.librespeed.fi/", DlURL: "backend/garbage.php", UlURL: "backend/empty.php", PingURL: "backend/empty.php", GetIPURL: "backend/getIP.php", Sponsor: "Hetzner"},
}

// url — адрес файла сервера: server + путь (с одним «/» между ними).
func (s lsServer) url(p string) string {
	return strings.TrimRight(s.Server, "/") + "/" + strings.TrimLeft(p, "/")
}

// city — город из названия «City, Country (Sponsor)».
func (s lsServer) city() string {
	n := s.Name
	if i := strings.Index(n, " ("); i > 0 {
		n = n[:i]
	}
	if i := strings.Index(n, ","); i > 0 {
		n = n[:i]
	}
	return strings.TrimSpace(n)
}

// ep — эндпоинты сервера для общих HTTP-замеров.
func (s lsServer) ep() *httpEP {
	host := s.Server
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.SplitN(host, "/", 2)[0]
	return &httpEP{
		name: "LibreSpeed (" + host + ")",
		ping: func() string { return s.url(s.PingURL) + "?r=" + randomSuffix() },
		down: func(n int64) string {
			mb := max(1, int64(math.Ceil(float64(n)/float64(1<<20))))
			return s.url(s.DlURL) + "?ckSize=" + strconv.FormatInt(mb, 10) + "&r=" + randomSuffix()
		},
		up:      func() string { return s.url(s.UlURL) + "?r=" + randomSuffix() },
		loss:    func() string { return s.url(s.PingURL) + "?r=" + randomSuffix() },
		chunk:   downloadChunk,
		upChunk: 16 << 20, // типовой post_max_size PHP — 20 МБ
	}
}

// Выбранный сервер помним 6 часов: перебор всего списка — это десятки
// запросов, незачем повторять его каждые 10 минут. Сбой сервера сбрасывает
// выбор.
var libreSel struct {
	mu   sync.Mutex
	srv  *lsServer
	at   time.Time
	list []lsServer
	lAt  time.Time
}

const libreSelTTL = 6 * time.Hour

// libreForget — сервер не ответил: при следующей проверке выбрать заново.
func libreForget() {
	libreSel.mu.Lock()
	libreSel.srv = nil
	libreSel.mu.Unlock()
}

// libreList — публичный список серверов (кэш на сутки; при сбое — запасной).
func libreList(ctx context.Context, c *http.Client) []lsServer {
	libreSel.mu.Lock()
	if len(libreSel.list) > 0 && time.Since(libreSel.lAt) < 24*time.Hour {
		l := libreSel.list
		libreSel.mu.Unlock()
		return l
	}
	libreSel.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var list []lsServer
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, libreListURL, nil)
	if err == nil {
		req.Header.Set("User-Agent", userAgent)
		if resp, err := c.Do(req); err == nil {
			if resp.StatusCode == http.StatusOK {
				_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list)
			}
			resp.Body.Close()
		}
	}
	list = slicesFilter(list, func(s lsServer) bool {
		return strings.HasPrefix(s.Server, "https://") && s.DlURL != "" && s.UlURL != "" && s.PingURL != ""
	})
	if len(list) == 0 {
		return libreFallback
	}
	libreSel.mu.Lock()
	libreSel.list, libreSel.lAt = list, time.Now()
	libreSel.mu.Unlock()
	return list
}

func slicesFilter[T any](in []T, keep func(T) bool) []T {
	out := in[:0:0]
	for _, v := range in {
		if keep(v) {
			out = append(out, v)
		}
	}
	return out
}

// libreRankMax — сколько серверов пингуем при выборе. Полный список —
// это сотни машин, перебор всех занял бы до минуты только на первом
// выборе; берём равномерно по всему списку, чтобы выборка покрыла разные
// регионы. Выбор помнится (libreSelTTL), так что цена разовая.
const libreRankMax = 50

// rankSample — равномерная выборка списка длиной не больше libreRankMax.
func rankSample(list []lsServer) []lsServer {
	if len(list) <= libreRankMax {
		return list
	}
	out := make([]lsServer, 0, libreRankMax)
	step := float64(len(list)) / float64(libreRankMax)
	for i := 0; i < libreRankMax; i++ {
		out = append(out, list[int(float64(i)*step)])
	}
	return out
}

// libreRank — серверы по возрастанию пинга (лучшая из двух проб; первая
// идёт на установку соединения). Не ответившие за 3 с — в конец не
// попадают вовсе. Ход отбора сообщается как доля «meta».
func libreRank(ctx context.Context, c *http.Client, list []lsServer, pg ProgressFn) []lsServer {
	type scored struct {
		s  lsServer
		ms float64
	}
	var mu sync.Mutex
	var out []scored
	done := 0
	total := len(list)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, s := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				mu.Lock()
				done++
				pg("meta", float64(done)/float64(total))
				mu.Unlock()
			}()
			sem <- struct{}{}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			best := math.Inf(1)
			for i := 0; i < 3; i++ {
				v, err := probeTTFBAt(pctx, c, s.url(s.PingURL)+"?r="+randomSuffix())
				if err != nil {
					break
				}
				if i > 0 && v < best {
					best = v
				}
			}
			if !math.IsInf(best, 1) {
				mu.Lock()
				out = append(out, scored{s, best})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].ms < out[j].ms })
	res := make([]lsServer, len(out))
	for i, o := range out {
		res[i] = o.s
	}
	return res
}

// libreIP — ответ getIP.php.
type libreIP struct {
	Processed string          `json:"processedString"` // «1.2.3.4 - ISP, RU (120 km)»
	Raw       json.RawMessage `json:"rawIspInfo"`      // объект ipinfo.io, null или ""
}

var asnPrefix = regexp.MustCompile(`^AS(\d+)\s+(.*)$`)

// libreParseIP разбирает getIP.php: IP, провайдер и номер AS (если есть).
func libreParseIP(r libreIP) (ip, isp string, asn int) {
	var raw struct {
		IP  string `json:"ip"`
		Org string `json:"org"`
	}
	if len(r.Raw) > 0 && r.Raw[0] == '{' {
		_ = json.Unmarshal(r.Raw, &raw)
	}
	ip = strings.TrimSpace(raw.IP)
	rest := ""
	if p := strings.SplitN(r.Processed, " - ", 2); len(p) == 2 {
		if ip == "" {
			ip = strings.TrimSpace(p[0])
		}
		rest = p[1]
	} else if ip == "" {
		ip = strings.TrimSpace(r.Processed)
	}
	if m := asnPrefix.FindStringSubmatch(strings.TrimSpace(raw.Org)); m != nil {
		asn, _ = strconv.Atoi(m[1])
		isp = strings.TrimSpace(m[2])
	} else if raw.Org != "" {
		isp = strings.TrimSpace(raw.Org)
	} else if rest != "" {
		// «ISP, RU (120 km)» → «ISP»
		if i := strings.Index(rest, " ("); i >= 0 {
			rest = rest[:i]
		}
		if i := strings.LastIndex(rest, ", "); i >= 0 {
			rest = rest[:i]
		}
		isp = strings.TrimSpace(rest)
	}
	if strings.EqualFold(isp, "Unknown ISP") {
		isp = ""
	}
	return ip, isp, asn
}

// libreMeta — сведения о подключении через getIP.php выбранного сервера.
func libreMeta(ctx context.Context, c *http.Client, s lsServer, res *Result) error {
	if s.GetIPURL == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(s.GetIPURL)+"?isp=true&r="+randomSuffix(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	res.HTTPProtocol = resp.Proto
	if resp.StatusCode >= 400 {
		if resp.StatusCode == http.StatusTooManyRequests {
			res.RateLimited = true
		}
		return &httpStatusErr{resp.StatusCode}
	}
	var r libreIP
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&r); err != nil {
		return err
	}
	res.ClientIP, res.Network, res.ASN = libreParseIP(r)
	res.IPVersion = ipVersion(res.ClientIP)
	return nil
}

// libreServer — сервер для проверки: запомненный или ближайший по пингу.
func libreServer(ctx context.Context, c *http.Client, pg ProgressFn) (lsServer, []lsServer, error) {
	libreSel.mu.Lock()
	if libreSel.srv != nil && time.Since(libreSel.at) < libreSelTTL {
		s := *libreSel.srv
		libreSel.mu.Unlock()
		return s, nil, nil
	}
	libreSel.mu.Unlock()
	ranked := libreRank(ctx, c, rankSample(libreList(ctx, c)), pg)
	if len(ranked) == 0 {
		return lsServer{}, nil, errors.New(T("err_libre_none"))
	}
	libreSel.mu.Lock()
	s := ranked[0]
	libreSel.srv, libreSel.at = &s, time.Now()
	libreSel.mu.Unlock()
	return s, ranked[1:], nil
}

// runLibre — проверка через ближайший сервер LibreSpeed. Если сервер не
// отвечает на getIP, пробуем следующий по пингу.
func runLibre(ctx context.Context, client *http.Client, cfg *Config, res *Result, pg ProgressFn) {
	pg("meta", 0)
	s, rest, err := libreServer(ctx, client, pg)
	if err != nil {
		res.Err = err.Error()
		return
	}
	for tries := 0; ; tries++ {
		err = libreMeta(ctx, client, s, res)
		if err == nil {
			break
		}
		libreForget()
		if tries >= 2 || len(rest) == 0 {
			res.Err = fmt.Sprintf(T("err_no_conn"), s.Name, err)
			return
		}
		s, rest = rest[0], rest[1:]
		libreSel.mu.Lock()
		libreSel.srv, libreSel.at = &s, time.Now()
		libreSel.mu.Unlock()
	}
	pg("meta", 1)
	res.ServerCity = s.city()
	res.Colo = s.Sponsor
	runHTTPPhases(ctx, client, s.ep(), cfg, res, pg)
	if res.Err != "" && !res.RateLimited {
		libreForget() // сервер подвёл — в следующий раз выбрать заново
	}
}
