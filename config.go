package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// cfgMu охраняет поля Config: конфиг меняют трей, панель, дашборд и агент
// из разных горутин, читают — цикл проверок и отрисовка. Писатели меняют
// поля только через app.updateCfg (Lock), читатели берут Snapshot (RLock).
var cfgMu sync.RWMutex

// cfgSaveMu выстраивает записи config.json в очередь: снимок для файла
// делается под ним же, поэтому позже начатая запись всегда свежее.
var cfgSaveMu sync.Mutex

// Config — настройки утилиты. Хранятся в config.json рядом с exe
// (если каталог недоступен для записи — в %APPDATA%\SpeedTestTray).
type Config struct {
	IntervalMin   int     `json:"interval_min"`          // период проверок, минут
	DownloadMB    int     `json:"download_mb"`           // объём теста загрузки, МБ
	UploadMB      int     `json:"upload_mb"`             // объём теста отдачи, МБ
	LatencyProbes int     `json:"latency_probes"`        // число проб для пинга/джиттера
	LossProbes    int     `json:"loss_probes"`           // число проб для оценки потерь (0 = выключено)
	BadMbps       float64 `json:"bad_mbps"`              // ниже — плохо: красная иконка + уведомление
	GoodMbps      float64 `json:"good_mbps"`             // выше — хорошо: зелёная; между — норма, жёлтая
	NotifyMode    string  `json:"notify_mode"`           // all / problems / off
	TimeoutSec    int     `json:"timeout_sec"`           // таймаут каждого этапа, секунд
	NetRateMs     int     `json:"net_rate_ms"`           // частота опроса сети/обновления живого графика, мс
	Lang          string  `json:"lang"`                  // язык интерфейса: ru / en (нет поля — по языку ОС)
	AutoUpdate    *bool   `json:"auto_update,omitempty"` // автообновление: nil = включено (выключается явно)
	AutoStart     *bool   `json:"autostart,omitempty"`   // автозапуск при старте Windows: nil = выключено (включается явно)
	PanelGraph    bool    `json:"panel_graph,omitempty"` // ВРЕМЕННО: вид панели — график (вариант В); список — по умолчанию
	Provider      string  `json:"provider"`              // сервис замера: cloudflare / mlab / librespeed (provider.go)

	// ИИ-агент: локальный llama-server + модель (запускается по кнопке на дашборде).
	AgentLlamaServer string `json:"agent_llama_server"` // путь до llama-server.exe (относительно exe или абсолютный)
	AgentModel       string `json:"agent_model"`        // путь до GGUF-модели
	AgentPort        int    `json:"agent_port"`         // порт llama-server на 127.0.0.1
	AgentDevice      string `json:"agent_device"`       // auto (NVIDIA по списку устройств) | cpu | имя устройства (Vulkan1)

	// Устаревший порог из старых config.json — только для миграции.
	ThresholdMbps float64 `json:"threshold_mbps,omitempty"`
}

func defaultConfig() Config {
	return Config{
		IntervalMin:   10,
		DownloadMB:    25,
		UploadMB:      10,
		LatencyProbes: 15,
		LossProbes:    100,
		BadMbps:       10,
		GoodMbps:      50,
		NotifyMode:    "all",
		TimeoutSec:    30,
		NetRateMs:     2000,
		Provider:      provCloudflare,

		AgentLlamaServer: filepath.Join("agent", serverExeName()),
		AgentModel:       filepath.Join("agent", "models", "lfm3-1.7b-q4_k_m.gguf"),
		AgentPort:        8090,
		AgentDevice:      "auto",
	}
}

// netRatesMs — допустимые частоты опроса сети (селектор «обновление» на дашборде).
var netRatesMs = []int{1000, 2000, 5000, 10000}

// nearestNetRateMs приводит частоту к ближайшему допустимому значению.
func nearestNetRateMs(ms int) int {
	if ms <= 0 {
		return netRatesMs[1] // 2 с
	}
	best := netRatesMs[0]
	for _, r := range netRatesMs {
		if absInt(ms-r) < absInt(ms-best) {
			best = r
		}
	}
	return best
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// normalize заполняет нулевые поля дефолтами и зажимает значения в разумные рамки.
func (c *Config) normalize() {
	d := defaultConfig()
	if c.IntervalMin <= 0 {
		c.IntervalMin = d.IntervalMin
	}
	c.IntervalMin = clampInt(c.IntervalMin, 1, 1440)
	if c.DownloadMB <= 0 {
		c.DownloadMB = d.DownloadMB
	}
	c.DownloadMB = clampInt(c.DownloadMB, 1, 1024)
	if c.UploadMB <= 0 {
		c.UploadMB = d.UploadMB
	}
	c.UploadMB = clampInt(c.UploadMB, 1, 1024)
	if c.LatencyProbes <= 0 {
		c.LatencyProbes = d.LatencyProbes
	}
	c.LatencyProbes = clampInt(c.LatencyProbes, 3, 50)
	c.LossProbes = clampInt(c.LossProbes, 0, 1000)
	// Миграция со старого одиночного порога: зелёный ≥ threshold,
	// красный < threshold/2 — так вела себя прежняя версия.
	if c.BadMbps <= 0 && c.GoodMbps <= 0 && c.ThresholdMbps > 0 {
		c.BadMbps = c.ThresholdMbps / 2
		c.GoodMbps = c.ThresholdMbps
	}
	if c.BadMbps <= 0 {
		c.BadMbps = d.BadMbps
	}
	if c.GoodMbps <= 0 {
		c.GoodMbps = d.GoodMbps
	}
	c.BadMbps = clampFloat(c.BadMbps, 1, 1000)
	c.GoodMbps = clampFloat(c.GoodMbps, 2, 10000)
	if c.BadMbps >= c.GoodMbps {
		c.BadMbps = c.GoodMbps / 2
	}
	switch c.NotifyMode {
	case "all", "problems", "off":
	default:
		c.NotifyMode = d.NotifyMode
	}
	if c.TimeoutSec <= 0 {
		c.TimeoutSec = d.TimeoutSec
	}
	c.TimeoutSec = clampInt(c.TimeoutSec, 5, 600)
	c.NetRateMs = nearestNetRateMs(c.NetRateMs)
	if !validProvider(c.Provider) { // нет поля (старый config.json) или опечатка
		c.Provider = d.Provider
	}
	switch c.Lang {
	case LangRu, LangEn:
	default:
		c.Lang = DetectLang()
	}
	if c.AgentLlamaServer == "" {
		c.AgentLlamaServer = d.AgentLlamaServer
	}
	if c.AgentModel == "" {
		c.AgentModel = d.AgentModel
	}
	if c.AgentPort <= 0 {
		c.AgentPort = d.AgentPort
	}
	c.AgentPort = clampInt(c.AgentPort, 1024, 65535)
	if c.AgentDevice == "" {
		c.AgentDevice = d.AgentDevice
	}
}

// Snapshot — согласованная копия настроек для чтения без гонок.
// Указатели AutoUpdate/AutoStart в копии общие, но их никто не меняет
// по месту: SetAutoUpdate/SetAutoStart подменяют указатель целиком.
func (c *Config) Snapshot() Config {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return *c
}

// AutoUpdateEnabled — включено ли автообновление: поле отсутствует
// (nil) или true; false — только явным выключением.
func (c Config) AutoUpdateEnabled() bool {
	return c.AutoUpdate == nil || *c.AutoUpdate
}

// SetAutoUpdate записывает явное значение переключателя.
func (c *Config) SetAutoUpdate(on bool) {
	c.AutoUpdate = &on
}

// AutoStartEnabled — включён ли автозапуск при старте Windows:
// поле отсутствует (nil) или false — выключено, true — явным включением.
func (c Config) AutoStartEnabled() bool {
	return c.AutoStart != nil && *c.AutoStart
}

// SetAutoStart записывает явное значение переключателя автозапуска.
func (c *Config) SetAutoStart(on bool) {
	c.AutoStart = &on
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// configPath возвращает путь к config.json: рядом с exe, а если каталог
// только для чтения — в профиле пользователя.
func configPath() string {
	name := "config.json"
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), ".probe"), os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.Close()
			os.Remove(filepath.Join(filepath.Dir(exe), ".probe"))
			return p
		}
	}
	if dir, err := os.UserConfigDir(); err == nil {
		p := filepath.Join(dir, "SpeedTestTray")
		_ = os.MkdirAll(p, 0o755)
		return filepath.Join(p, name)
	}
	return name
}

// LoadConfig читает config.json (create=true — создаёт с дефолтами при отсутствии).
func LoadConfig(create bool) (*Config, string) {
	path := configPath()
	cfg := defaultConfig()
	data, err := os.ReadFile(path)
	if err == nil {
		if perr := json.Unmarshal(data, &cfg); perr != nil {
			fmt.Fprintln(os.Stderr, T("cfg_parse_err", path, perr))
			cfg = defaultConfig()
			// не терять файл молча: следующая запись затёрла бы его
			// дефолтами — откладываем копию для разбора (только в режиме
			// трея; -once/-netmon файлы не трогают)
			if create {
				bad := path + ".bad-" + time.Now().Format("20060102-150405")
				if os.Rename(path, bad) == nil {
					appLogf("config: %s повреждён (%v) — копия %s, настройки по умолчанию", path, perr, bad)
					err = os.ErrNotExist // пересоздать config.json с дефолтами
				}
			}
		}
	} else if !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, T("cfg_read_err", path, err))
	}
	cfg.normalize()
	SetLang(cfg.Lang)
	if create && os.IsNotExist(err) {
		if err := cfg.Save(path); err != nil {
			fmt.Fprintln(os.Stderr, T("cfg_write_err", path, err))
		}
	}
	return &cfg, path
}

// Save атомарно записывает конфиг в файл. Нельзя звать под cfgMu.Lock:
// снимок для записи берётся здесь же под RLock.
func (c *Config) Save(path string) error {
	cfgSaveMu.Lock()
	defer cfgSaveMu.Unlock()
	cfgMu.RLock()
	data, err := json.MarshalIndent(c, "", "  ")
	cfgMu.RUnlock()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o644)
}
