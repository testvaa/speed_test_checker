package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// speed.cloudflare.com — тот же публичный API, которым пользуется
// сайт speed.cloudflare.net. Ключи не нужны.
const baseURL = "https://speed.cloudflare.com"

// Без браузерных заголовков /meta отвечает 403 (версию берём из main.version).
var userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 SpeedTestTray/" + version

// Result — итог одной проверки (аналог сводки на speed.cloudflare.net).
type Result struct {
	Timestamp    time.Time
	Provider     string // сервис замера: cloudflare / mlab / librespeed
	DownloadMbps float64
	UploadMbps   float64
	PingMs       float64 // пинг без нагрузки (TTFB)
	PingDownMs   float64 // пинг во время загрузки
	PingUpMs     float64 // пинг во время отдачи
	JitterMs     float64 // вариация задержки
	LossPct      float64 // доля неудачных проб, %
	ClientIP     string
	IPVersion    string // IPv4 / IPv6
	Network      string // провайдер (asOrganization)
	ASN          int
	ServerCity   string // город сервера замера
	Colo         string // IATA-код точки присутствия
	HTTPProtocol string // например HTTP/2
	Truncated    bool   // тест обрезан по таймауту, скорость посчитана по факту
	RateLimited  bool   // сервис ответил 429 (слишком часто проверяем)
	Err          string // непусто — проверка не удалась
}

// ProgressFn сообщает о ходе проверки: phase (meta/ping/download/upload/loss)
// и доля выполнения 0..1. Может вызываться из горутин — реализация должна
// быть потокобезопасной.
type ProgressFn func(phase string, frac float64)

// meta — поля ответа GET /meta.
type meta struct {
	ClientIP     string `json:"clientIp"`
	HTTPProtocol string `json:"httpProtocol"`
	ASN          int    `json:"asn"`
	ASOrg        string `json:"asOrganization"`
	Colo         struct {
		IATA string `json:"iata"`
		City string `json:"city"`
	} `json:"colo"`
}

// httpEP — HTTP-сервис замера: где брать пробы задержки, данные для
// загрузки и куда отправлять отдачу. Cloudflare и LibreSpeed устроены
// одинаково (GET с размером, POST в «пустой» обработчик), отличаются адресами.
type httpEP struct {
	name    string               // имя для сообщений об ошибках
	ping    func() string        // пустой ответ — проба TTFB
	down    func(n int64) string // ответ из n байт (или чуть больше)
	up      func() string        // POST, тело отбрасывается
	loss    func() string        // мелкий запрос для оценки потерь
	chunk   int64                // наибольший запрос загрузки
	upChunk int64                // наибольший запрос отдачи (0 — одним запросом)
}

// cfEP — эндпоинты speed.cloudflare.com.
var cfEP = &httpEP{
	name:  "Cloudflare",
	ping:  func() string { return baseURL + "/__down?bytes=0" },
	down:  func(n int64) string { return baseURL + "/__down?bytes=" + fmt.Sprint(n) },
	up:    func() string { return baseURL + "/__up" },
	loss:  func() string { return baseURL + "/__down?bytes=10&r=" + randomSuffix() },
	chunk: downloadChunk,
}

func newHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 32,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   true,
		},
	}
}

// runCheckBudget — общий срок всей проверки. У этапов есть свои таймауты,
// но проба пинга без них могла висеть вечно на зависшем сервере волонтёра;
// по истечении бюджета незавершённая проверка превращается в ошибку.
const runCheckBudget = 5 * time.Minute

// RunCheck выполняет полную проверку выбранным сервисом в порядке:
// сведения о подключении → пинг/джиттер → загрузка (с пингом под
// нагрузкой) → отдача → потери.
func RunCheck(cfg *Config, progress ProgressFn) *Result {
	prov := cfg.Provider
	if !validProvider(prov) {
		prov = provCloudflare
	}
	res := &Result{Timestamp: time.Now(), Provider: prov}
	pg := func(phase string, frac float64) {
		if progress != nil {
			progress(phase, frac)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), runCheckBudget)
	defer cancel()
	switch prov {
	case provMLab:
		runMLab(ctx, cfg, res, pg)
	case provLibre:
		client := newHTTPClient()
		defer client.CloseIdleConnections()
		runLibre(ctx, client, cfg, res, pg)
	default:
		client := newHTTPClient()
		defer client.CloseIdleConnections()
		runCloudflare(ctx, client, cfg, res, pg)
	}
	return res
}

// runCloudflare — проверка через speed.cloudflare.com.
func runCloudflare(ctx context.Context, client *http.Client, cfg *Config, res *Result, pg ProgressFn) {
	pg("meta", 0)
	m, err := fetchMeta(ctx, client)
	if err != nil {
		res.Err = fmt.Sprintf(T("err_no_conn"), "speed.cloudflare.com", err)
		return
	}
	pg("meta", 1)
	res.ClientIP = m.ClientIP
	res.Network = m.ASOrg
	res.ASN = m.ASN
	res.Colo = m.Colo.IATA
	res.ServerCity = m.Colo.City
	if res.ServerCity == "" {
		res.ServerCity = coloCity(m.Colo.IATA)
	}
	res.HTTPProtocol = m.HTTPProtocol
	res.IPVersion = ipVersion(m.ClientIP)
	runHTTPPhases(ctx, client, cfEP, cfg, res, pg)
}

// runHTTPPhases — общие этапы HTTP-сервиса после сведений о подключении.
func runHTTPPhases(ctx context.Context, client *http.Client, ep *httpEP, cfg *Config, res *Result, pg ProgressFn) {
	probe := func(ctx context.Context) (float64, error) { return probeTTFBAt(ctx, client, ep.ping()) }
	// Пинг без нагрузки и джиттер (первая проба — прогрев, не считаем).
	if err := measureLatency(ctx, probe, cfg.LatencyProbes, res, pg); err != nil {
		res.Err = err.Error()
		return
	}
	if err := measureDownload(ctx, client, ep, cfg, res, pg); err != nil {
		res.Err = err.Error()
		return
	}
	if err := measureUpload(ctx, client, ep, cfg, res, pg); err != nil {
		res.Err = err.Error()
		return
	}
	res.LossPct = measureLoss(ctx, cfg.LossProbes, pg, func(ctx context.Context) lossOutcome {
		return httpLossProbe(ctx, client, ep.loss())
	})
}

// ipVersion — «IPv4» / «IPv6» по адресу клиента ("" — не разобрать).
func ipVersion(s string) string {
	ip := net.ParseIP(s)
	switch {
	case ip == nil:
		return ""
	case ip.To4() != nil:
		return "IPv4"
	}
	return "IPv6"
}

func fetchMeta(ctx context.Context, c *http.Client) (*meta, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/meta", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://speed.cloudflare.net/")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var m meta
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("/meta: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&m); err != nil {
		return nil, err
	}
	if m.ClientIP == "" {
		return nil, errors.New(T("err_meta_empty"))
	}
	return &m, nil
}

// probeTTFB — проба TTFB к Cloudflare (её же использует анализатор сети).
func probeTTFB(ctx context.Context, c *http.Client) (float64, error) {
	return probeTTFBAt(ctx, c, cfEP.ping())
}

// probeTTFBAt возвращает время до первого байта ответа на GET u, мс.
func probeTTFBAt(ctx context.Context, c *http.Client, u string) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	start := time.Now()
	var first time.Time
	trace := &httptrace.ClientTrace{
		GotFirstResponseByte: func() { first = time.Now() },
	}
	*req = *req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	// любой ответ, даже 4xx, — пройденный круг: 429 при пробе не должен
	// прятать ограничение, его увидит загрузка и включит паузу
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if first.IsZero() {
		first = time.Now()
	}
	return float64(first.Sub(start).Microseconds()) / 1000, nil
}

// probeFn — одна проба задержки, мс.
type probeFn func(ctx context.Context) (float64, error)

// latencyProbeTimeout — срок одной пробы пинга: сервер волонтёра может
// принять соединение и молчать; без срока проба висела бы вечно.
const latencyProbeTimeout = 10 * time.Second

func measureLatency(ctx context.Context, probe probeFn, probes int, res *Result, pg ProgressFn) error {
	pctx, cancel := context.WithTimeout(ctx, latencyProbeTimeout)
	if _, err := probe(pctx); err != nil { // прогрев соединения
		cancel()
		return fmt.Errorf(T("err_ping"), err)
	}
	cancel()
	samples := make([]float64, 0, probes)
	for i := 0; i < probes; i++ {
		pctx, cancel := context.WithTimeout(ctx, latencyProbeTimeout)
		v, err := probe(pctx)
		cancel()
		if err == nil {
			samples = append(samples, v)
		}
		pg("ping", float64(i+1)/float64(probes))
	}
	if len(samples) < 2 {
		return errors.New(T("err_ping_all"))
	}
	res.PingMs, res.JitterMs = latencyStats(samples)
	return nil
}

// latencyStats — средняя задержка и джиттер (среднее изменение между
// соседними пробами). Нужно хотя бы две пробы.
func latencyStats(samples []float64) (avg, jitter float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	var sum float64
	for i, v := range samples {
		sum += v
		if i > 0 {
			d := v - samples[i-1]
			if d < 0 {
				d = -d
			}
			jitter += d
		}
	}
	avg = sum / float64(len(samples))
	if len(samples) > 1 {
		jitter /= float64(len(samples) - 1)
	}
	return avg, jitter
}

// probeWhileRunning шлёт TTFB-пробы к Cloudflare, пока не закроют stop
// (анализатор сети); сам закрывает out.
func probeWhileRunning(ctx context.Context, c *http.Client, stop <-chan struct{}, out chan<- float64) {
	probeLoop(ctx, func(ctx context.Context) (float64, error) { return probeTTFB(ctx, c) }, 0, stop, out)
}

// probeLoop шлёт пробы probe, пока не закроют stop, с паузой gap между
// ними; сам закрывает out.
func probeLoop(ctx context.Context, probe probeFn, gap time.Duration, stop <-chan struct{}, out chan<- float64) {
	defer close(out)
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		default:
		}
		if v, err := probe(ctx); err == nil {
			select {
			case out <- v:
			default:
			}
		}
		if gap > 0 {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-time.After(gap):
			}
		}
	}
}

func avgChan(ch chan float64) float64 {
	var sum float64
	n := 0
	for v := range ch {
		sum += v
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// downloadChunk — размер одного запроса __down. Cloudflare охотно отдаёт
// небольшие запросы, но одиночные на 100 МБ начинает отклонять (HTTP 403,
// «1 байт»), поэтому большой объём качается последовательными кусками —
// так же устроен и сам speed.cloudflare.net.
const downloadChunk = int64(25) << 20

// measureDownload качает download_mb и меряет скорость; заодно
// параллельные пробы дают пинг под нагрузкой. Если этап сорвался по
// таймауту, почти ничего не получив (медленный старт), — одна повторная
// попытка с новым запасом времени.
func measureDownload(ctx context.Context, c *http.Client, ep *httpEP, cfg *Config, res *Result, pg ProgressFn) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = downloadAttempt(ctx, c, ep, cfg, res, pg)
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
	return err
}

func downloadAttempt(ctx context.Context, c *http.Client, ep *httpEP, cfg *Config, res *Result, pg ProgressFn) error {
	n := int64(cfg.DownloadMB) << 20
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
	defer cancel()

	stop := make(chan struct{})
	loaded := make(chan float64, 64)
	go probeLoop(ctx, func(ctx context.Context) (float64, error) { return probeTTFBAt(ctx, c, ep.ping()) }, 0, stop, loaded)
	defer func() {
		close(stop)
		res.PingDownMs = avgChan(loaded)
	}()

	var total, lastMark int64
	var first time.Time
	var readErr error
	buf := make([]byte, 64*1024)
	for total < n && readErr == nil {
		want := n - total
		if ep.chunk > 0 && want > ep.chunk {
			want = ep.chunk
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.down(want), nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", userAgent)
		trace := &httptrace.ClientTrace{
			GotFirstResponseByte: func() {
				if first.IsZero() {
					first = time.Now()
				}
			},
		}
		*req = *req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
		resp, err := c.Do(req)
		if err != nil {
			return fmt.Errorf(T("err_dl"), err)
		}
		if resp.StatusCode >= 400 {
			code := resp.StatusCode
			resp.Body.Close()
			if code == http.StatusTooManyRequests {
				res.RateLimited = true
			}
			return fmt.Errorf(T("err_dl_http"), code, ep.name)
		}
		pg("download", float64(total)/float64(n))
		got := int64(0)
		for {
			k, rerr := resp.Body.Read(buf)
			total += int64(k)
			got += int64(k)
			if total-lastMark >= 256<<10 || rerr != nil { // прогресс каждые ~256 КБ
				lastMark = total
				pg("download", min(1, float64(total)/float64(n)))
			}
			if rerr != nil {
				if rerr != io.EOF { // EOF — нормальное завершение куска
					readErr = rerr
				}
				break
			}
		}
		resp.Body.Close()
		if got == 0 && readErr == nil { // пустой ответ — дальше крутиться бессмысленно
			break
		}
	}
	pg("download", 1)

	if total < 1<<20 { // меньше мегабайта — это не измерение
		if readErr != nil {
			return fmt.Errorf(T("err_dl_short"), total, readErr)
		}
		return fmt.Errorf(T("err_dl_short2"), total)
	}
	if total < n {
		res.Truncated = true
	}
	if first.IsZero() {
		first = time.Now()
	}
	res.DownloadMbps = mbps(total, time.Since(first))
	return nil
}

// countReader считает прочитанные из него байты (для замера отдачи).
type countReader struct {
	r    io.Reader
	read atomic.Int64
}

func (cr *countReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.read.Add(int64(n))
	return n, err
}

// minUpChunk — ниже этого размера кусок отдачи не уменьшаем: если сервер
// отклоняет и такой, эндпоинт отдачи нерабочий (413 превратится в ошибку).
const minUpChunk = 1 << 18

// measureUpload отправляет upload_mb случайных байт (кусками по
// ep.upChunk, если сервис не принимает большие запросы); параллельные
// пробы дают пинг под нагрузкой отдачи.
func measureUpload(ctx context.Context, c *http.Client, ep *httpEP, cfg *Config, res *Result, pg ProgressFn) error {
	n := int64(cfg.UploadMB) << 20
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
	defer cancel()

	chunk := n
	if ep.upChunk > 0 && chunk > ep.upChunk {
		chunk = ep.upChunk
	}
	payload := make([]byte, chunk)
	if _, err := rand.Read(payload); err != nil {
		return fmt.Errorf(T("err_ul"), err)
	}

	stop := make(chan struct{})
	loaded := make(chan float64, 64)
	go probeLoop(ctx, func(ctx context.Context) (float64, error) { return probeTTFBAt(ctx, c, ep.ping()) }, 0, stop, loaded)

	var done atomic.Int64 // байты завершённых кусков
	var cur atomic.Pointer[countReader]
	sent := func() int64 {
		s := done.Load()
		if cr := cur.Load(); cr != nil {
			s += cr.read.Load()
		}
		return s
	}

	pg("upload", 0)
	pollStop := make(chan struct{})
	go func() { // прогресс отдачи — опрос счётчика прочитанных байт
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-pollStop:
				return
			case <-t.C:
				pg("upload", min(1, float64(sent())/float64(n)))
			}
		}
	}()

	start := time.Now()
	var upErr error
	for done.Load() < n {
		k := min(chunk, n-done.Load())
		cr := &countReader{r: bytes.NewReader(payload[:k])}
		cur.Store(cr)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.up(), cr)
		if err != nil {
			upErr = err
			break
		}
		req.ContentLength = k
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.Do(req) // возвращается, когда тело отправлено и пришёл ответ
		if err != nil {
			upErr = err
			break
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			res.RateLimited = true
		}
		if resp.StatusCode == http.StatusRequestEntityTooLarge && chunk > minUpChunk {
			// сервер волонтёра не принимает такие куски (лимит PHP на POST),
			// уменьшаем вдвое и пробуем снова; содержимое — случайное
			chunk /= 2
			continue
		}
		if resp.StatusCode >= 400 {
			upErr = &httpStatusErr{resp.StatusCode}
			break
		}
		cur.Store(nil)
		done.Add(k)
	}
	elapsed := time.Since(start)
	total := sent()
	close(pollStop)
	pg("upload", 1)
	close(stop)
	res.PingUpMs = avgChan(loaded)

	var se *httpStatusErr
	switch {
	case upErr == nil:
	case errors.As(upErr, &se):
		return fmt.Errorf(T("err_ul_http"), se.code, ep.name)
	case errors.Is(upErr, context.DeadlineExceeded) && total >= 5<<20:
		// Таймаут при большом объёме — не ошибка: считаем скорость по
		// фактически отправленному и помечаем тест как обрезанный
		// (так же, как у загрузки). Порог 5 МБ отсекает «ничего не успели».
		res.Truncated = true
		res.UploadMbps = mbps(total, elapsed)
		return nil
	default:
		return fmt.Errorf(T("err_ul"), upErr)
	}
	if total < n/2 { // отправили меньше половины — не измерение
		return fmt.Errorf(T("err_ul_short"), total, n)
	}
	res.UploadMbps = mbps(total, elapsed)
	return nil
}

// httpStatusErr — сервис ответил кодом ошибки.
type httpStatusErr struct{ code int }

func (e *httpStatusErr) Error() string { return fmt.Sprintf("HTTP %d", e.code) }

// lossOutcome — итог одной пробы потерь.
type lossOutcome int

const (
	lossOK   lossOutcome = iota // ответ дошёл
	lossFail                    // нет ответа — потеря
	lossSkip                    // не считается (ограничение сервиса, 429)
)

// httpLossProbe — мелкий GET: любой HTTP-ответ, даже 4xx/5xx, значит, что
// запрос и ответ дошли — это не потеря. 429 («слишком часто») —
// ограничение сервиса, а не сбой сети: такие пробы не считаем вовсе.
func httpLossProbe(ctx context.Context, c *http.Client, u string) lossOutcome {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return lossFail
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return lossFail
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return lossSkip
	}
	return lossOK
}

// measureLoss оценивает долю потерь: probes мелких параллельных проб
// (пачками по 10). 0 — выключено.
func measureLoss(ctx context.Context, probes int, pg ProgressFn, probe func(ctx context.Context) lossOutcome) float64 {
	if probes <= 0 {
		return 0
	}
	const parallel = 10
	var ok, fail, done atomic.Int64
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i := 0; i < probes; i++ {
		wg.Add(1)
		go func() {
			defer func() {
				done.Add(1)
				pg("loss", float64(done.Load())/float64(probes))
				wg.Done()
			}()
			sem <- struct{}{}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			switch probe(pctx) {
			case lossOK:
				ok.Add(1)
			case lossFail:
				fail.Add(1)
			}
		}()
	}
	wg.Wait()
	total := ok.Load() + fail.Load()
	if total == 0 {
		return 0
	}
	return float64(fail.Load()) / float64(total) * 100
}

func mbps(bytes int64, d time.Duration) float64 {
	sec := d.Seconds()
	if sec <= 0 {
		return 0
	}
	return float64(bytes) * 8 / sec / 1e6
}

func randomSuffix() string {
	var b [6]byte
	rand.Read(b[:])
	return url.QueryEscape(fmt.Sprintf("%x", b[:]))
}

// coloCity переводит IATA-код точки присутствия Cloudflare в город.
var coloCities = map[string]string{
	"AMS": "Амстердам", "ARN": "Стокгольм", "ATH": "Афины", "ATL": "Атланта",
	"BCN": "Барселона", "BER": "Берлин", "BRU": "Брюссель", "BUD": "Будапешт",
	"BUH": "Бухарест", "CPH": "Копенгаген", "DME": "Москва", "DUS": "Дюссельдорф",
	"DXB": "Дубай", "EWR": "Нью-Йорк", "FRA": "Франкфурт", "HAM": "Гамбург",
	"HEL": "Хельсинки", "IST": "Стамбул", "KBP": "Киев", "KIV": "Кишинёв",
	"LCA": "Ларнака", "LED": "Санкт-Петербург", "LHR": "Лондон", "LIS": "Лиссабон",
	"LUX": "Люксембург", "LYS": "Лион", "MAD": "Мадрид", "MAN": "Манчестер",
	"MIL": "Милан", "MRS": "Марсель", "MUC": "Мюнхен", "OSL": "Осло",
	"OTP": "Бухарест", "PRG": "Прага", "RIX": "Рига", "SOF": "София",
	"TLL": "Таллин", "TLV": "Тель-Авив", "VIE": "Вена", "VNO": "Вильнюс",
	"WAW": "Варшава", "ZAG": "Загреб", "YYZ": "Торонто", "ORD": "Чикаго",
	"IAD": "Ашберн", "DFW": "Даллас", "LAX": "Лос-Анджелес", "SJC": "Сан-Хосе",
	"SEA": "Сиэтл", "MIA": "Майами", "SIN": "Сингапур", "HKG": "Гонконг",
	"NRT": "Токио",
}

// coloCitiesEn — английские названия тех же городов.
var coloCitiesEn = map[string]string{
	"AMS": "Amsterdam", "ARN": "Stockholm", "ATH": "Athens", "ATL": "Atlanta",
	"BCN": "Barcelona", "BER": "Berlin", "BRU": "Brussels", "BUD": "Budapest",
	"BUH": "Bucharest", "CPH": "Copenhagen", "DME": "Moscow", "DUS": "Düsseldorf",
	"DXB": "Dubai", "EWR": "New York", "FRA": "Frankfurt", "HAM": "Hamburg",
	"HEL": "Helsinki", "IST": "Istanbul", "KBP": "Kyiv", "KIV": "Chișinău",
	"LCA": "Larnaca", "LED": "Saint Petersburg", "LHR": "London", "LIS": "Lisbon",
	"LUX": "Luxembourg", "LYS": "Lyon", "MAD": "Madrid", "MAN": "Manchester",
	"MIL": "Milan", "MRS": "Marseille", "MUC": "Munich", "OSL": "Oslo",
	"OTP": "Bucharest", "PRG": "Prague", "RIX": "Riga", "SOF": "Sofia",
	"TLL": "Tallinn", "TLV": "Tel Aviv", "VIE": "Vienna", "VNO": "Vilnius",
	"WAW": "Warsaw", "ZAG": "Zagreb", "YYZ": "Toronto", "ORD": "Chicago",
	"IAD": "Ashburn", "DFW": "Dallas", "LAX": "Los Angeles", "SJC": "San Jose",
	"SEA": "Seattle", "MIA": "Miami", "SIN": "Singapore", "HKG": "Hong Kong",
	"NRT": "Tokyo",
}

func coloCity(iata string) string {
	table := coloCities
	if Lang() == LangEn {
		table = coloCitiesEn
	}
	if city, ok := table[iata]; ok {
		return city
	}
	return iata
}

// coloCityKnown — город по IATA-коду, если он есть в таблице.
func coloCityKnown(iata string) (string, bool) {
	table := coloCities
	if Lang() == LangEn {
		table = coloCitiesEn
	}
	city, ok := table[iata]
	return city, ok
}
