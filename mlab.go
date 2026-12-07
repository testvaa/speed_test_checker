package main

// M-Lab NDT7 (github.com/m-lab/ndt-server/blob/main/spec/ndt7-protocol.md):
// сервер выдаёт Locate API, загрузка и отдача идут по WebSocket ~10 с
// каждая. Сервер присылает текстовые сообщения с замерами ядра (TCPInfo).
// Пинг и потери NDT7 не меряет — их даём HTTPS-пробами к тому же серверу
// (время до первого байта ответа по уже открытому соединению, как у
// Cloudflare). Время TCP-подключения не годится: VPN-клиенты и прокси в
// режиме TUN принимают соединение сами, и «пинг» выходит меньше миллисекунды.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

const (
	mlabLocateURL = "https://locate.measurementlab.net/v2/nearest/ndt/ndt7"
	ndt7Proto     = "net.measurementlab.ndt.v7"
	ndt7Duration  = 10 * time.Second // длительность каждого направления по спецификации
	ndt7MaxMsg    = 1 << 22          // наибольшее сообщение отдачи (спецификация допускает до 16 МиБ)
	ndt7MinMsg    = 1 << 13
)

// mlabTarget — сервер из ответа Locate.
type mlabTarget struct {
	Machine  string `json:"machine"`
	Location struct {
		City    string `json:"city"`
		Country string `json:"country"`
	} `json:"location"`
	URLs map[string]string `json:"urls"`
}

// ndt7Meas — текстовое сообщение с замерами (поля, которые нам нужны).
type ndt7Meas struct {
	ConnectionInfo *struct {
		Client string `json:"Client"`
	} `json:"ConnectionInfo"`
	AppInfo *struct {
		NumBytes    int64 `json:"NumBytes"`
		ElapsedTime int64 `json:"ElapsedTime"` // мкс
	} `json:"AppInfo"`
	TCPInfo *struct {
		BytesReceived int64 `json:"BytesReceived"`
		ElapsedTime   int64 `json:"ElapsedTime"` // мкс
		MinRTT        int64 `json:"MinRTT"`      // мкс
	} `json:"TCPInfo"`
}

// mlabLocate — ближайшие серверы NDT7 (с одноразовыми токенами доступа).
func mlabLocate(ctx context.Context, res *Result) ([]mlabTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := url.Values{"client_name": {"speedtest-tray"}, "client_version": {version}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mlabLocateURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := newHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		res.RateLimited = true
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusErr{resp.StatusCode}
	}
	var body struct {
		Results []mlabTarget `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, err
	}
	var out []mlabTarget
	for _, t := range body.Results {
		if t.URLs["wss:///ndt/v7/download"] != "" && t.URLs["wss:///ndt/v7/upload"] != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, errors.New(T("err_mlab_none"))
	}
	return out, nil
}

// mlabSite — код площадки из имени машины: «mlab1-fra05.…» → FRA,
// «ndt-hel396982-….» → HEL.
var mlabSiteRe = regexp.MustCompile(`(?:^|-)([a-z]{3})\d{2,}`)

func mlabSite(machine string) string {
	first := strings.SplitN(machine, ".", 2)[0]
	if m := mlabSiteRe.FindStringSubmatch(first); m != nil {
		return strings.ToUpper(m[1])
	}
	return ""
}

// runMLab — проверка через M-Lab NDT7.
func runMLab(ctx context.Context, cfg *Config, res *Result, pg ProgressFn) {
	pg("meta", 0)
	targets, err := mlabLocate(ctx, res)
	if err != nil {
		res.Err = fmt.Sprintf(T("err_no_conn"), "locate.measurementlab.net", err)
		return
	}
	t := targets[0]
	pg("meta", 1)
	res.HTTPProtocol = "NDT7 (WebSocket)"
	res.Colo = mlabSite(t.Machine)
	if city, ok := coloCityKnown(res.Colo); ok {
		res.ServerCity = city
	} else {
		res.ServerCity = t.Location.City
	}

	dl, _ := url.Parse(t.URLs["wss:///ndt/v7/download"])
	// мелкий запрос мимо обработчиков NDT7: сервер отвечает коротким 404
	pingURL := func() string { return "https://" + dl.Host + "/speedtest-tray/ping?r=" + randomSuffix() }
	client := newHTTPClient()
	defer client.CloseIdleConnections()
	probe := func(ctx context.Context) (float64, error) { return probeTTFBAt(ctx, client, pingURL()) }

	if err := measureLatency(ctx, probe, cfg.LatencyProbes, res, pg); err != nil {
		res.Err = err.Error()
		return
	}
	if err := ndt7Download(ctx, t.URLs["wss:///ndt/v7/download"], probe, res, pg); err != nil {
		res.Err = fmt.Sprintf(T("err_dl"), err)
		return
	}
	if err := ndt7Upload(ctx, t.URLs["wss:///ndt/v7/upload"], probe, res, pg); err != nil {
		res.Err = fmt.Sprintf(T("err_ul"), err)
		return
	}
	res.LossPct = measureLoss(ctx, cfg.LossProbes, pg, func(ctx context.Context) lossOutcome {
		return httpLossProbe(ctx, client, pingURL())
	})
}

// loadedProbes запускает пробы задержки под нагрузкой (раз в 250 мс,
// чтобы не нагружать чужой сервер лишним);
// возвращённая функция останавливает их и отдаёт среднее.
func loadedProbes(ctx context.Context, probe probeFn) func() float64 {
	stop := make(chan struct{})
	out := make(chan float64, 128)
	go probeLoop(ctx, probe, 250*time.Millisecond, stop, out)
	return func() float64 {
		close(stop)
		return avgChan(out)
	}
}

// progressTicker сообщает долю прошедшего времени этапа, пока не закроют stop.
func progressTicker(phase string, pg ProgressFn, start time.Time, stop <-chan struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			select {
			case <-stop: // финальный pg(phase,1) уже ушёл — не перебивать его меньшей долей
				return
			default:
			}
			pg(phase, min(1, float64(time.Since(start))/float64(ndt7Duration)))
		}
	}
}

// ndt7Download — сервер шлёт данные ~10 с и закрывает соединение.
func ndt7Download(ctx context.Context, u string, probe probeFn, res *Result, pg ProgressFn) error {
	ctx, cancel := context.WithTimeout(ctx, ndt7Duration+8*time.Second)
	defer cancel()
	ws, err := wsDial(ctx, u, ndt7Proto)
	if err != nil {
		var he *wsHandshakeErr
		if errors.As(err, &he) && he.code == http.StatusTooManyRequests {
			res.RateLimited = true
		}
		return err
	}
	defer ws.Close()
	if dl, ok := ctx.Deadline(); ok {
		ws.SetDeadline(dl)
	}
	stopLoad := loadedProbes(ctx, probe)
	start := time.Now()
	stopPg := make(chan struct{})
	go progressTicker("download", pg, start, stopPg)

	var total int64
	var first, last time.Time
	err = ws.ReadLoop(func(n int) {
		now := time.Now()
		if first.IsZero() {
			first = now
		}
		last = now
		total += int64(n)
	}, func(b []byte) {
		var m ndt7Meas
		if json.Unmarshal(b, &m) == nil && m.ConnectionInfo != nil && res.ClientIP == "" {
			if h, _, e := net.SplitHostPort(m.ConnectionInfo.Client); e == nil {
				res.ClientIP = h
				res.IPVersion = ipVersion(h)
			}
		}
	})
	close(stopPg)
	pg("download", 1)
	res.PingDownMs = stopLoad()
	if err != nil && !errors.Is(err, errWSClosed) {
		// оборвалось по сроку, но данных достаточно — считаем по факту
		if total < 1<<20 || !isTimeout(err) {
			if total < 1<<20 {
				return fmt.Errorf(T("err_dl_short"), total, err)
			}
			return err
		}
		res.Truncated = true
	}
	if total < 1<<20 {
		return fmt.Errorf(T("err_dl_short2"), total)
	}
	res.DownloadMbps = mbps(total, last.Sub(first))
	return nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// ndt7Upload — клиент шлёт данные ~10 с; скорость — по числу байт, которые
// сервер подтвердил приёмом (TCPInfo.BytesReceived), а не по тому, что
// ушло в буфер сокета.
func ndt7Upload(ctx context.Context, u string, probe probeFn, res *Result, pg ProgressFn) error {
	ctx, cancel := context.WithTimeout(ctx, ndt7Duration+8*time.Second)
	defer cancel()
	ws, err := wsDial(ctx, u, ndt7Proto)
	if err != nil {
		var he *wsHandshakeErr
		if errors.As(err, &he) && he.code == http.StatusTooManyRequests {
			res.RateLimited = true
		}
		return err
	}
	defer ws.Close()
	if dl, ok := ctx.Deadline(); ok {
		ws.SetDeadline(dl)
	}

	// замеры сервера читаем параллельно с отправкой
	var srvBytes, srvElapsed atomic.Int64
	readDone := make(chan error, 1)
	go func() {
		readDone <- ws.ReadLoop(nil, func(b []byte) {
			var m ndt7Meas
			if json.Unmarshal(b, &m) != nil {
				return
			}
			if m.TCPInfo != nil && m.TCPInfo.ElapsedTime > 0 && m.TCPInfo.BytesReceived > 0 {
				srvBytes.Store(m.TCPInfo.BytesReceived)
				srvElapsed.Store(m.TCPInfo.ElapsedTime)
			} else if m.AppInfo != nil && m.AppInfo.ElapsedTime > 0 && srvBytes.Load() == 0 {
				srvBytes.Store(m.AppInfo.NumBytes)
				srvElapsed.Store(m.AppInfo.ElapsedTime)
			}
			// res здесь не трогаем: горутина может пережить функцию
		})
	}()

	payload := make([]byte, ndt7MaxMsg)
	if _, err := rand.Read(payload); err != nil {
		return err
	}
	stopLoad := loadedProbes(ctx, probe)
	start := time.Now()
	stopPg := make(chan struct{})
	go progressTicker("upload", pg, start, stopPg)

	var sent int64
	size := ndt7MinMsg
	var werr error
	for time.Since(start) < ndt7Duration {
		// размер сообщения растёт вместе с отправленным (как в эталонном клиенте)
		if size < ndt7MaxMsg && int64(size) <= sent/16 {
			size *= 2
		}
		if werr = ws.WriteBinary(payload[:size]); werr != nil {
			break
		}
		sent += int64(size)
	}
	elapsed := time.Since(start)
	close(stopPg)
	pg("upload", 1)
	res.PingUpMs = stopLoad()
	if werr == nil {
		_ = ws.CloseNormal()
		select { // ждём ответный close и последние замеры сервера
		case <-readDone:
		case <-time.After(3 * time.Second):
		}
	}
	if b, us := srvBytes.Load(), srvElapsed.Load(); b > 0 && us > 0 {
		if werr != nil {
			res.Truncated = true // отдача оборвалась, но замеры сервера есть
		}
		res.UploadMbps = float64(b) * 8 / float64(us) // бит/мкс = Мбит/с
		return nil
	}
	if werr != nil && sent < 1<<20 {
		return werr
	}
	if sent < 1<<20 {
		return fmt.Errorf(T("err_ul_short"), sent, int64(1<<20))
	}
	res.UploadMbps = mbps(sent, elapsed)
	return nil
}
